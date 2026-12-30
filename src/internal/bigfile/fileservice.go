package bigfile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"novera/internal/bigfile/document"
	"novera/internal/bigfile/session"
	"novera/internal/nativedialog"
	"novera/internal/paths"
	"novera/internal/workspace"
)

// searchTimeout bounds a single find call so a no-match search on a huge file
// cannot run forever. The UI shows "searching…" while it runs.
const searchTimeout = 60 * time.Second
const (
	resolveLineExactScanBytes int64 = 8 << 20
	resolveLineTimeout              = 5 * time.Second
)

// defaultWindowBytes is the byte budget for one editor window. The editor never
// holds more than a few of these regardless of file size, so a 400 GB file and
// a 4 KB file cost the same in memory.
const defaultWindowBytes = 1 << 20 // 1 MiB

const (
	// Bound backward alignment on very long lines without clipping the page.
	windowLineLookback = 2400
	// windowLineTarget is the number of logical lines a window aims to include.
	windowLineTarget = 2000
)

// FileService exposes streaming, windowed access to very large files. It is
// bound to the frontend by Wails; the whole-file content never crosses the
// bridge — only bounded, line-aligned windows do.
type FileService struct {
	reg         *session.Registry
	workspace   *workspace.Service
	dialogPaths map[string]struct{} // explicit native selections, retained for this service session

	serviceMu       sync.Mutex
	serviceStopping bool
	serviceStopDone chan struct{}
	serviceStopErr  error
	rendererMu      sync.Mutex
	rendererID      string

	editMu        sync.Mutex
	preparedEdits map[string]struct{}

	sqlMu          sync.Mutex
	sqlSummary     map[string]cachedSQLSummary // cached by file id and immutable document generation
	sqlUseSeq      uint64
	csvCursors     csvGridCursorRegistry
	searchRequests searchRequestRegistry

	jobOnce sync.Once
	jobMgr  *jobManager
}

// NewFileService constructs the service with an empty session registry.
func NewFileService() *FileService {
	s := &FileService{
		reg:           session.New(),
		dialogPaths:   make(map[string]struct{}),
		preparedEdits: make(map[string]struct{}),
		sqlSummary:    make(map[string]cachedSQLSummary),
	}
	return s
}

// NewWorkspaceFileService restricts renderer-supplied opens to the current
// workspace. Native dialog selections remain available across tab reopens.
func NewWorkspaceFileService(ws *workspace.Service) *FileService {
	s := NewFileService()
	s.workspace = ws
	return s
}

// FileMeta describes a freshly opened file.
type FileMeta struct {
	Generation                   uint64  `json:"generation"`
	IndexDeferred                bool    `json:"indexDeferred"`
	FileID                       string  `json:"fileId"`
	Path                         string  `json:"path"`
	Size                         int64   `json:"size"`
	Encoding                     string  `json:"encoding"`
	EncodingConfidence           float64 `json:"encodingConfidence"`
	EncodingRequiresConfirmation bool    `json:"encodingRequiresConfirmation"`
	EncodingOverride             string  `json:"encodingOverride"`
	HasBOM                       bool    `json:"hasBOM"`
	Detected                     string  `json:"detected"`
	Binary                       bool    `json:"binary"`
	Editable                     bool    `json:"editable"` // UTF-8/ASCII + LF: in-window editing allowed
}

// Window is a bounded, line-aligned slice of the file decoded to UTF-8, plus
// the per-line global coordinates the editor gutter needs.
type Window struct {
	Revision      string  `json:"revision"`
	ContinuesLine bool    `json:"continuesLine"`
	FileID        string  `json:"fileId"`
	StartByte     int64   `json:"startByte"`   // global byte offset of the first line
	NextByte      int64   `json:"nextByte"`    // feed to GetNextWindow to continue
	Text          string  `json:"text"`        // lines joined with "\n"
	LineOffsets   []int64 `json:"lineOffsets"` // global byte offset per line
	LineNumbers   []int64 `json:"lineNumbers"` // global line number per line (approx until indexed)
	AtBOF         bool    `json:"atBof"`
	AtEOF         bool    `json:"atEof"`
	Approx        bool    `json:"approx"` // line numbers are approximate (index not ready)
}

// OpenViaDialog shows a native open-file dialog and opens the chosen file. A
// cancelled dialog returns an empty FileMeta (FileID == "") with a nil error.
func (s *FileService) OpenViaDialog() (FileMeta, error) {
	if err := s.ensureServiceRunning(); err != nil {
		return FileMeta{}, err
	}
	renderer := s.reg.RendererEpoch()
	path, err := nativedialog.Selection(application.Get().Dialog.OpenFile().
		CanChooseFiles(true).
		SetTitle("Open file in Novera").
		AddFilter("All files (*.*)", "*.*").
		AddFilter("Data & dumps (*.sql, *.csv, *.tsv, *.log, *.txt, *.json)", "*.sql;*.csv;*.tsv;*.log;*.txt;*.json").
		PromptForSingleSelection())
	if err != nil {
		return FileMeta{}, err
	}
	if strings.TrimSpace(path) == "" {
		return FileMeta{}, nil // cancelled
	}
	return s.openDialogFile(path, renderer)
}

func (s *FileService) openDialogFile(path string, renderer uint64) (FileMeta, error) {
	meta, err := s.openFile(path, renderer, nil)
	if err == nil {
		s.serviceMu.Lock()
		s.dialogPaths[filepath.Clean(meta.Path)] = struct{}{}
		s.serviceMu.Unlock()
	}
	return meta, err
}

// OpenFile opens path, starts background indexing, and returns its metadata.
// Opening a file is intentionally non-mutating: adjacent recovery artifacts
// are left untouched for an explicit, user-confirmed recovery workflow.
func (s *FileService) OpenFile(path string) (FileMeta, error) {
	renderer := s.reg.RendererEpoch()
	if s.workspace == nil {
		return s.openFile(path, renderer, nil)
	}
	if filepath.IsAbs(path) {
		s.serviceMu.Lock()
		_, approved := s.dialogPaths[filepath.Clean(path)]
		s.serviceMu.Unlock()
		if approved {
			return s.openFile(path, renderer, nil)
		}
	}
	root, generation := workspace.ApprovalWorkspaceIdentity(s.workspace)
	rel := path
	if filepath.IsAbs(path) {
		var err error
		rel, err = paths.Rel(root, path)
		if err != nil {
			return FileMeta{}, err
		}
	}
	// ResolveEntry rejects linked parents. Refuse a linked final entry too,
	// before any regular-file open can follow it onto a local or remote target.
	abs, err := paths.ResolveEntry(root, rel)
	if err != nil {
		return FileMeta{}, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return FileMeta{}, err
	}
	if !info.Mode().IsRegular() {
		return FileMeta{}, fmt.Errorf("workspace large-file opens require a regular file without linked components; use the native open dialog for an external file")
	}
	validate := func() error {
		currentRoot, currentGeneration := workspace.ApprovalWorkspaceIdentity(s.workspace)
		if currentRoot != root || currentGeneration != generation {
			return workspace.ErrWorkspaceChanged
		}
		return nil
	}
	return s.openFile(abs, renderer, validate)
}

func (s *FileService) openFile(path string, renderer uint64, validate func() error) (FileMeta, error) {
	if err := s.ensureServiceRunning(); err != nil {
		return FileMeta{}, err
	}
	if validate != nil {
		if err := validate(); err != nil {
			return FileMeta{}, err
		}
	}
	f, err := s.reg.OpenForRenderer(path, renderer)
	if err != nil {
		return FileMeta{}, err
	}
	defer f.Release()
	if validate != nil {
		if err := validate(); err != nil {
			f.Release()
			_ = s.CloseFile(f.ID)
			return FileMeta{}, err
		}
	}
	return viewerFileMeta(f), nil
}

func viewerFileMeta(f *session.File) FileMeta {
	m := f.Doc.Metadata()
	return FileMeta{
		Generation:                   f.Generation,
		IndexDeferred:                f.Doc.IndexDeferred(),
		FileID:                       f.ID,
		Path:                         m.Path,
		Size:                         m.Size,
		Encoding:                     m.Encoding,
		EncodingConfidence:           m.EncodingConfidence,
		EncodingRequiresConfirmation: m.EncodingRequiresConfirmation,
		EncodingOverride:             m.EncodingOverride,
		HasBOM:                       m.HasBOM,
		Detected:                     m.FileType,
		Binary:                       m.Binary,
		Editable:                     !m.Binary && m.EncodingOverride == "" && !m.EncodingRequiresConfirmation && editableEncoding(m.Encoding, m.LineEnding),
	}
}

// CloseFile releases one OpenFile and tears down resources on the last close.
func (s *FileService) CloseFile(fileID string) error {
	if err := s.ensureServiceRunning(); err != nil {
		return err
	}
	s.rendererMu.Lock()
	release, err := s.reg.ReleaseOwner(fileID)
	if err != nil || release == nil {
		s.rendererMu.Unlock()
		return err
	}
	handle, unblock, err := s.finishOwnerRelease(*release)
	s.rendererMu.Unlock()
	defer unblock()
	if err != nil || handle == nil {
		return err
	}
	return handle.Finish()
}

// FileSize re-stats the file on disk and returns its current size. Cheap — used
// to poll a growing file (tail/follow) without reopening it.
func (s *FileService) FileSize(fileID string) (int64, error) {
	f, ok := s.reg.Get(fileID)
	if !ok {
		return 0, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	st, err := f.Doc.CurrentFileState()
	if err != nil {
		return 0, err
	}
	return st.Size, nil
}

// RefreshFile reloads the file from disk under the same id (fresh size + line
// index), for following a growing file or picking up external changes. It
// fails while edits are staged; discarding them requires the explicit
// DiscardEdits operation.
func (s *FileService) RefreshFile(fileID string) (FileMeta, error) {
	if err := s.ensureServiceRunning(); err != nil {
		return FileMeta{}, err
	}
	transition, err := s.reg.BeginTransition(fileID)
	if err != nil {
		return FileMeta{}, err
	}
	return s.refreshGeneration(fileID, transition)
}

// SetViewerEncoding reopens exactly the viewed generation for reading and
// searching. An empty encoding restores automatic detection.
func (s *FileService) SetViewerEncoding(fileID string, generation uint64, encoding string) (FileMeta, error) {
	if err := s.ensureServiceRunning(); err != nil {
		return FileMeta{}, err
	}
	transition, err := s.reg.BeginEncodingTransition(fileID, generation, encoding)
	if err != nil {
		return FileMeta{}, err
	}
	return s.refreshGeneration(fileID, transition)
}

func (s *FileService) refreshGeneration(fileID string, transition *session.Transition) (FileMeta, error) {
	if transition.HasUnsavedEdits() {
		transition.Abort()
		return FileMeta{}, session.ErrStagedEdits
	}
	unblockJobs := s.jobs().blockFile(fileID)
	defer unblockJobs()
	s.cancelSearchRequestsForFile(fileID)
	s.jobs().cancelFile(fileID)
	// Revoke issued continuation offsets before the registry begins installing a
	// new generation. A refresh failure merely forces the old grid to restart
	// from byte zero; a successful refresh cannot inherit an old cursor.
	s.csvCursors.invalidateFile(fileID)
	f, err := transition.Reopen(true)
	if err != nil {
		return FileMeta{}, err
	}
	defer f.Release()
	s.releasePreparedEdit(fileID)
	s.invalidateSQLSummary(fileID)
	return viewerFileMeta(f), nil
}

// SearchHit is one match (or a not-found / timed-out / unsupported result).
type SearchHit struct {
	Found    bool  `json:"found"`
	Offset   int64 `json:"offset"`
	Length   int   `json:"length"`
	Line     int64 `json:"line"`     // approximate until the index is built
	TimedOut bool  `json:"timedOut"` // search hit the time budget before finishing
	// Unsupported is set when the query can't be searched in the file's encoding
	// (e.g. regex over a UTF-16/Windows-125x file, or a term with characters not
	// representable in that encoding) — so the UI can say so instead of "no matches".
	Unsupported bool   `json:"unsupported"`
	Message     string `json:"message"`
}

// SearchAllHit is one match in a whole-file search, with a preview line.
type SearchAllHit struct {
	Approximate bool   `json:"approximate"`
	Offset      int64  `json:"offset"`
	Length      int    `json:"length"`
	Line        int64  `json:"line"`
	Preview     string `json:"preview"`
}

// SearchAllResult holds up to MaxHits matches plus a truncation flag.
type SearchAllResult struct {
	Hits        []SearchAllHit `json:"hits"`
	Truncated   bool           `json:"truncated"`
	TimedOut    bool           `json:"timedOut"`
	Unsupported bool           `json:"unsupported"`
	Message     string         `json:"message"`
}

// LineResolution distinguishes a real offset zero, an approximate known line
// start, a line proven absent, an incomplete index, and a bounded-scan fallback.
// When Exact is false and Found is true, ResolvedLine is the actual line at
// Offset; it must not be mistaken for proof that the requested line was found.
type LineResolution struct {
	IndexFailed   bool  `json:"indexFailed"`
	Offset        int64 `json:"offset"`
	ResolvedLine  int64 `json:"resolvedLine"`
	Exact         bool  `json:"exact"`
	Found         bool  `json:"found"`
	IndexComplete bool  `json:"indexComplete"`
	Limited       bool  `json:"limited"`
}

// ResolveLine maps a positive 1-based line number under a hard 8 MiB exact-scan
// budget and a timeout. Source read failures remain errors; a timeout fallback
// is returned explicitly and never reported as proof that the line is absent.
func (s *FileService) ResolveLine(fileID string, line int64) (LineResolution, error) {
	if line < 1 {
		return LineResolution{}, errors.New("line number must be positive")
	}
	ctx, cancel := context.WithTimeout(context.Background(), resolveLineTimeout)
	defer cancel()
	resolution, err := s.resolveLineContext(ctx, fileID, line)
	if err != nil &&
		errors.Is(ctx.Err(), context.DeadlineExceeded) &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		resolution.Limited = true
		return resolution, nil
	}
	return resolution, err
}

// resolveLineContext is the cancellable core used by focused tests. The
// current session registry has generation leases but no foreground-operation
// cancellation registry, so Close/Refresh wait for this bounded lease.
func (s *FileService) resolveLineContext(ctx context.Context, fileID string, line int64) (LineResolution, error) {
	if line < 1 {
		return LineResolution{}, errors.New("line number must be positive")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LineResolution{}, err
	}
	f, ok := s.reg.Get(fileID)
	if !ok {
		return LineResolution{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if err := f.Doc.ValidateUnchanged(); err != nil {
		return LineResolution{}, err
	}

	lookup, lookupErr := f.Doc.LookupLineStart(ctx, line, resolveLineExactScanBytes)
	resolution := lineResolutionFromLookup(lookup, f.Doc.IndexProgress().Done)
	resolution.IndexFailed = f.Doc.IndexFailed()
	if lookupErr != nil {
		if stateErr := f.Doc.ValidateUnchanged(); stateErr != nil {
			return LineResolution{}, stateErr
		}
		return resolution, lookupErr
	}
	if err := f.Doc.ValidateUnchanged(); err != nil {
		return LineResolution{}, err
	}
	return resolution, nil
}

func lineResolutionFromLookup(lookup document.LineStartLookupResult, indexComplete bool) LineResolution {
	resolution := LineResolution{
		Offset:        lookup.Offset,
		ResolvedLine:  lookup.Line,
		Found:         lookup.HasPosition,
		IndexComplete: indexComplete,
	}
	switch lookup.Status {
	case document.LineStartLookupExact:
		resolution.Exact = true
		resolution.Found = true
	case document.LineStartLookupAbsent:
		return LineResolution{IndexComplete: true}
	case document.LineStartLookupPending:
		resolution.IndexComplete = false
	case document.LineStartLookupLimited:
		resolution.IndexComplete = true
		resolution.Limited = true
	}
	return resolution
}

// GetWindow returns a bounded, decoded window beginning at the line that
// contains startByte.
func (s *FileService) GetWindow(fileID string, startByte int64, maxBytes int) (Window, error) {
	if err := validateSearchFileID(fileID); err != nil {
		return Window{}, err
	}
	f, ok := s.reg.Get(fileID)
	if !ok {
		return Window{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	return displayWindow(f, func(view *session.File) (Window, error) {
		return boundedWindowForFile(view, startByte, maxBytes, true, -1)
	})
}

// GetNextWindow continues forward from a previous window's NextByte.
func (s *FileService) GetNextWindow(fileID string, fromByte int64, maxBytes int) (Window, error) {
	if err := validateSearchFileID(fileID); err != nil {
		return Window{}, err
	}
	f, ok := s.reg.Get(fileID)
	if !ok {
		return Window{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	return displayWindow(f, func(view *session.File) (Window, error) {
		return boundedWindowForFile(view, fromByte, maxBytes, false, -1)
	})
}

// GetPrevWindow returns the bounded decoded window immediately preceding
// currentStart. Its NextByte is exactly currentStart.
func (s *FileService) GetPrevWindow(fileID string, currentStart int64, maxBytes int) (Window, error) {
	if err := validateSearchFileID(fileID); err != nil {
		return Window{}, err
	}
	f, ok := s.reg.Get(fileID)
	if !ok {
		return Window{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	return displayWindow(f, func(view *session.File) (Window, error) {
		return previousBoundedWindowForFile(view, currentStart, maxBytes)
	})
}
