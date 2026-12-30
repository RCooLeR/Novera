// Package workspace is the Wails service that owns all filesystem access for
// the open project. It enforces path containment, atomic writes, optimistic
// concurrency (stale-write detection), and UTF-8-safe truncation.
package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"novera/internal/artifacts"
	"novera/internal/jobs"
)

// markerRe matches task annotations in their canonical form only — the marker
// word immediately followed (optionally after spaces) by ":" or "(", e.g.
// "TODO:", "FIXME :", "HACK(jdoe):". Requiring that punctuation avoids flagging
// the bare words where they appear in prose, keyword lists, or this scanner's
// own source (which previously produced spurious "Problems" entries).
var markerRe = regexp.MustCompile(`\b(TODO|FIXME|HACK|XXX)\b\s*[:(]`)

const (
	// maxEditorBytes caps how much of a file we hand to the editor. Larger files
	// are flagged TooLarge so the UI shows a placeholder instead. This ceiling is
	// dictated by reality, not caution: the file is read fully into memory, sent
	// across the WebView2 bridge, and held by Monaco as a single JavaScript
	// string — and V8 caps a string at ~512 MiB, with Monaco already crawling
	// well before that. 64 MiB is the largest size that stays usable; multi-GB
	// files need a paged/streaming viewer, not the text editor.
	maxEditorBytes = 64 << 20 // 64 MiB
	// binarySniffBytes is how many leading bytes we inspect for NUL to classify
	// a file as binary.
	binarySniffBytes = 8000
)

var (
	// ErrStale indicates the on-disk file changed since the editor last read it.
	ErrStale = errors.New("file changed on disk since it was last read")
	// ErrWorkspaceChanged indicates a queued operation no longer belongs to the
	// active workspace incarnation and was rejected before resolving its path.
	ErrWorkspaceChanged = errors.New("workspace changed while the operation was pending")
	// ErrRawTooLarge indicates that an internal byte-faithful read was refused
	// before allocation because it exceeds the caller's snapshot budget.
	ErrRawTooLarge = errors.New("file exceeds raw read limit")
	// ErrRawNotRegular indicates that an internal byte-faithful read targeted a
	// directory, device, pipe, or another non-regular object.
	ErrRawNotRegular = errors.New("path is not a regular file")
)

// Info describes the currently open workspace.
type Info struct {
	Root   string `json:"root"`
	Name   string `json:"name"`
	IsOpen bool   `json:"isOpen"`
}

// Entry is a single directory child, used to build the file tree lazily.
type Entry struct {
	Name    string `json:"name"`
	Path    string `json:"path"` // slash-separated, relative to root
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"modTime"` // unix milliseconds
}

// FileContent is the result of reading a file for the editor.
type FileContent struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Revision  string `json:"revision"` // sha256 of on-disk bytes
	Truncated bool   `json:"truncated"`
	Binary    bool   `json:"binary"`
	TooLarge  bool   `json:"tooLarge"`
	Size      int64  `json:"size"`
	// Encoding is the detected on-disk text encoding (utf-8, utf-8-bom, utf-16le,
	// utf-16be, latin-1). Content is always UTF-8; this tells the UI when the file
	// was not UTF-8 so it can warn and round-trip the encoding on save.
	Encoding string `json:"encoding"`
}

// WriteResult is returned after a successful write and carries the new revision
// so the editor can keep its optimistic-concurrency token current.
type WriteResult struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Warning  string `json:"warning,omitempty"`
}

// SelfWriteNotifier lets the workspace announce a path it is about to write so a
// file-change watcher can suppress the resulting fs event as Novera's own echo
// rather than reporting it as an external change.
type SelfWriteNotifier interface{ Suppress(abs string) }

// Service is the bound Wails service.
type Service struct {
	mu             sync.RWMutex
	root           string
	rootGeneration uint64
	operations     map[<-chan struct{}]context.CancelFunc
	trusted        os.FileInfo
	draftRecovery  draftRecoveryState
	// Open and Close mutate the one process-global workspace root. Serializing
	// them prevents concurrent bridge calls from interleaving validation and
	// mutation; the renderer additionally orders them by user intent.
	transitionMu sync.Mutex
	rootProbes   chan struct{}      // initialized under transitionMu, outlives a cancelled lookup
	deleteReview *deleteReview      // single-use Explorer confirmation, protected by transitionMu
	selfWrite    SelfWriteNotifier  // optional; set once at startup
	jobs         *jobs.Service      // optional; tracks long data-tool ops
	arts         *artifacts.Service // optional; registers data-tool outputs as artifacts

	// Serialize editor writes so two renderer saves cannot both validate the
	// same revision and then race their atomic renames. External processes can
	// still change the file, so the optimistic revision remains a best-effort
	// cross-process check.
	editorWriteMu sync.Mutex

	tableMu        sync.Mutex
	tableCache     *tableResult  // most-recent filtered/sorted table result, served paged
	browseCur      *browseCursor // open streaming reader for sequential browse paging
	browseSequence uint64        // per-service lease sequence, never reset on a workspace switch
	tableIdx       *tableIndex   // sparse row->byte-offset index for fast random access
}

// New constructs the workspace service.
func New() *Service { return &Service{} }

// WireSelfWriteNotifier wires a watcher that should ignore Novera's own atomic
// saves. It is a package function (not a method) so Wails doesn't expose this
// internal wiring as a bound frontend call. Call once at startup before any write.
func WireSelfWriteNotifier(s *Service, n SelfWriteNotifier) { s.selfWrite = n }

// WireJobsAndArtifacts wires the jobs ledger and artifact registry so long
// data-tool operations show up as tracked jobs and their outputs are registered
// as artifacts (with lineage). Package function so it isn't bound to the UI.
// Call once at startup.
func WireJobsAndArtifacts(s *Service, j *jobs.Service, a *artifacts.Service) {
	s.jobs = j
	s.arts = a
}

// Root returns the current absolute workspace root (empty if none open). It is
// also shared with sibling services (e.g. git) that operate on the same root.
func (s *Service) Root() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.root
}

func (s *Service) workspaceSnapshot() (root string, generation uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.root, s.rootGeneration
}

func (s *Service) validateWorkspaceSnapshot(root string, generation uint64) error {
	currentRoot, currentGeneration := s.workspaceSnapshot()
	if currentGeneration != generation || currentRoot != root {
		return ErrWorkspaceChanged
	}
	return nil
}

// Open sets the active workspace to dir after validating it is a directory.
func (s *Service) Open(dir string) (Info, error) {
	return s.Restore(context.Background(), dir)
}

// Restore also lets the welcome screen cancel a slow network folder lookup.
func (s *Service) Restore(ctx context.Context, dir string) (Info, error) {
	return s.openRoot(ctx, dir, resolveRoot)
}

func (s *Service) openRoot(ctx context.Context, dir string, resolve func(string) rootLookup) (Info, error) {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	if dir == "" {
		return Info{}, errors.New("no directory provided")
	}
	result := s.lookupRoot(ctx, dir, resolve)
	if result.err != nil {
		return Info{}, result.err
	}
	abs, st := result.path, result.info
	s.mu.Lock()
	s.draftRecovery.enterRoot(s.root, abs, st)
	s.root = abs
	s.cancelOperationsLocked()
	s.rootGeneration++
	s.deleteReview = nil
	s.trusted = nil
	s.mu.Unlock()
	s.tableMu.Lock()
	s.tableCache = nil // don't carry a prior workspace's table result across opens
	s.dropBrowseCursor()
	s.dropTableIndex()
	s.tableMu.Unlock()
	return Info{Root: abs, Name: filepath.Base(abs), IsOpen: true}, nil
}

// Close clears the active workspace.
func (s *Service) Close() {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	s.mu.Lock()
	s.draftRecovery.enterRoot(s.root, "", nil)
	s.root = ""
	s.cancelOperationsLocked()
	s.rootGeneration++
	s.deleteReview = nil
	s.trusted = nil
	s.mu.Unlock()
	s.tableMu.Lock()
	s.tableCache = nil
	s.dropBrowseCursor()
	s.dropTableIndex()
	s.tableMu.Unlock()
}

// Current returns info about the open workspace.
func (s *Service) Current() Info {
	root := s.Root()
	if root == "" {
		return Info{}
	}
	return Info{Root: root, Name: filepath.Base(root), IsOpen: true}
}
