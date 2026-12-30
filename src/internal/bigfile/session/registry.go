// Package session tracks files opened in the editor. Each open file keeps a
// streaming document handle plus its background-indexing lifecycle. Registry
// leases prevent close, refresh, and shutdown from closing a document while an
// RPC is still using that exact generation.
package session

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"novera/internal/bigfile/document"
	"novera/internal/bigfile/manualedit"
)

var (
	// ErrStagedEdits prevents refresh from silently replacing a generation
	// while its edit session still owns unsaved changes.
	ErrStagedEdits             = errors.New("session: file has staged edits")
	ErrUnknownFile             = errors.New("session: unknown file id")
	ErrFileClosing             = errors.New("session: file is closing")
	ErrTransitioning           = errors.New("session: file lifecycle transition is in progress")
	ErrInvalidTransition       = errors.New("session: invalid lifecycle transition")
	ErrOpenFileLimit           = errors.New("session: open file limit reached")
	ErrOpenInFlightLimit       = errors.New("session: concurrent open limit reached")
	ErrFileIDSequenceExhausted = errors.New("session: file id sequence is exhausted")
	ErrFileGenerationExhausted = errors.New("session: file generation sequence is exhausted")
	ErrRegistryStopped         = errors.New("session: registry is shutting down")
)

const (
	// These bounds cover retained descriptors, per-document caches, indexers,
	// and native opens that have not yet reached registry admission.
	DefaultMaxOpenFiles       = 128
	DefaultMaxConcurrentOpens = 4

	// Generations cross the JSON bridge as numbers. Values above this limit
	// cannot be compared exactly by JavaScript.
	MaxBridgeFileGeneration uint64 = 1<<53 - 1
)

// File is a lease on one immutable document generation. Callers must Release
// every File returned by Open, Reopen, Get, or GetEdit.
//
// Edit is populated by GetEdit. That lease additionally owns the file's
// single-writer edit lock, making manualedit.Session safe across concurrent
// bridge calls without serializing unrelated document reads.
type File struct {
	ID         string
	Doc        *document.FileDocument
	Path       string
	Generation uint64
	Edit       *manualedit.Session

	entry       *entry
	editLocked  bool
	releaseOnce sync.Once
}

const (
	noEdits uint32 = iota
	unsavedEdits
	savedEdits
)

// HasStagedEdits reports the last completed edit lease's status, including
// revisions already saved to a separate copy. Reading it never waits for an
// edit job or requires a nested lease during a registry transition.
func (f *File) HasStagedEdits() bool {
	return f != nil && f.entry != nil && f.entry.editStatus.Load() != noEdits
}

// Release relinquishes this operation's ownership of the document generation.
// It is safe to call more than once.
func (f *File) Release() {
	if f == nil || f.entry == nil {
		return
	}
	f.releaseOnce.Do(func() {
		if f.editLocked {
			status := noEdits
			if f.Edit.HasEdits() {
				status = unsavedEdits
				if f.Edit.SavedCopy() {
					status = savedEdits
				}
			}
			f.entry.editStatus.Store(status)
			f.entry.editMu.Unlock()
		}
		f.entry.mu.Lock()
		if f.editLocked {
			f.entry.editLeases--
		}
		f.entry.leases--
		if f.entry.leases < 0 {
			panic("session: negative lease count")
		}
		f.entry.cond.Broadcast()
		f.entry.mu.Unlock()
	})
}

// EditSession returns the staging session, creating a legacy size-bound
// session on first use. Production FileService staging installs an exact
// source-bound session with InstallEditSession before accepting edited bytes.
func (f *File) EditSession() *manualedit.Session {
	if f == nil || !f.editLocked {
		panic("session: EditSession requires an edit lease")
	}
	if f.entry.edit == nil {
		f.entry.edit = manualedit.NewSession(f.Doc.Size(), manualedit.DefaultMaxInsertedBytes)
	}
	f.Edit = f.entry.edit
	return f.Edit
}

// InstallEditSession installs the first exact source-bound staging session.
// It is valid only on a GetEdit lease. A concurrently installed session cannot
// occur because edit leases are single-writer, but the existing value is
// returned defensively so callers never replace staged state.
func (f *File) InstallEditSession(edit *manualedit.Session) (*manualedit.Session, error) {
	if f == nil || !f.editLocked {
		return nil, errors.New("session: InstallEditSession requires an edit lease")
	}
	if edit == nil {
		return nil, errors.New("session: edit session is required")
	}
	if f.entry.edit == nil {
		f.entry.edit = edit
	}
	f.Edit = f.entry.edit
	return f.Edit, nil
}

// ResetEdits discards all staged edits. It is valid only on an edit lease.
func (f *File) ResetEdits() {
	if f == nil || !f.editLocked {
		panic("session: ResetEdits requires an edit lease")
	}
	f.entry.edit = nil
	f.Edit = nil
}

type entry struct {
	mu   sync.Mutex
	cond *sync.Cond

	id         string
	path       string
	doc        *document.FileDocument
	identity   os.FileInfo // descriptor identity for deduplication, never a freshness check
	generation uint64
	owners     int // successful opens, protected by Registry.mu
	leases     int // short-lived operations on this generation
	editLeases int
	releasing  bool
	transition bool
	closing    bool

	editMu     sync.Mutex
	edit       *manualedit.Session
	editStatus atomic.Uint32

	cancelIndex context.CancelFunc
	indexWG     sync.WaitGroup
}

func newEntry(id, path string, doc *document.FileDocument, identity os.FileInfo) *entry {
	e := &entry{id: id, path: path, doc: doc, identity: identity, generation: 1, owners: 1}
	e.cond = sync.NewCond(&e.mu)
	return e
}

// Registry tracks open files by id. Safe for concurrent use.
type Registry struct {
	mu          sync.Mutex
	files       map[string]*entry
	seq         int64
	renderer    uint64
	maxOpen     int
	maxOpening  int
	openCount   int
	opening     int
	openingDone chan struct{}

	stopping     bool
	shutdownDone chan struct{}
	shutdownErr  error

	// Detached close handles still consume retained-open slots until Finish
	// closes their exact descriptors.
	closing map[*CloseHandle]struct{}

	// candidateTransitionHook is an internal deterministic-test seam. Tests set
	// it before starting concurrent opens and never mutate it afterwards.
	candidateTransitionHook func()
}

// New returns an empty registry with production resource limits.
func New() *Registry { return NewWithLimit(DefaultMaxOpenFiles) }

// NewWithLimit constructs a registry with a bounded retained-file limit.
func NewWithLimit(maxOpen int) *Registry {
	if maxOpen <= 0 {
		maxOpen = DefaultMaxOpenFiles
	}
	maxOpening := DefaultMaxConcurrentOpens
	if maxOpening > maxOpen {
		maxOpening = maxOpen
	}
	return &Registry{
		files:      make(map[string]*entry),
		closing:    make(map[*CloseHandle]struct{}),
		maxOpen:    maxOpen,
		maxOpening: maxOpening,
	}
}

// Open opens path as a streaming document. Aliases of an already retained
// regular file are identity-deduplicated and return a lease on the existing
// session instead of consuming another descriptor/cache/indexer slot.
// Each successful Open needs both Release for this lease and a matching
// Close when its owner is done, even if another owner has the same ID.
func (r *Registry) Open(path string) (*File, error) {
	return r.OpenForRenderer(path, r.RendererEpoch())
}

// RendererEpoch is captured before workspace resolution or native dialogs,
// either of which can outlive the renderer that requested the open.
func (r *Registry) RendererEpoch() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.renderer
}

func (r *Registry) OpenForRenderer(path string, renderer uint64) (*File, error) {
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return nil, ErrRegistryStopped
	}
	if renderer != r.renderer {
		r.mu.Unlock()
		return nil, errRendererChanged
	}
	if r.opening >= r.maxOpening {
		limit := r.maxOpening
		r.mu.Unlock()
		return nil, fmt.Errorf("%w (%d)", ErrOpenInFlightLimit, limit)
	}
	r.opening++
	r.mu.Unlock()
	defer r.finishOpening()

	doc, err := document.OpenFile(path)
	if err != nil {
		return nil, err
	}
	candidateInfo, err := doc.OpenedFileInfo()
	if err != nil {
		_ = doc.Close()
		return nil, fmt.Errorf("session: stat opened file %q: %w", path, err)
	}

	for {
		r.mu.Lock()
		if r.stopping {
			r.mu.Unlock()
			return nil, errors.Join(ErrRegistryStopped, doc.Close())
		}
		if renderer != r.renderer {
			r.mu.Unlock()
			return nil, errors.Join(errRendererChanged, doc.Close())
		}

		var transitioning *entry
		for _, e := range r.files {
			e.mu.Lock()
			available := !e.closing && e.doc != nil
			if available {
				// An unavailable drive must not stall or reject unrelated opens.
				// The retained descriptor's identity changes only on Reopen.
				if os.SameFile(e.identity, candidateInfo) && doc.CanShareIdentity(e.doc) {
					if e.transition || e.releasing {
						if r.candidateTransitionHook != nil {
							r.candidateTransitionHook()
						}
						transitioning = e
						e.mu.Unlock()
						break
					}
					if !e.doc.OriginalFileState().Equal(doc.OriginalFileState()) {
						e.mu.Unlock()
						r.mu.Unlock()
						return nil, errors.Join(fmt.Errorf("%w. Reload the existing viewer before opening the file again", document.ErrSourceChanged), doc.Close())
					}
					// Reserve the owner before unlocking. Even closing a redundant
					// descriptor can block on a disconnected share.
					e.owners++
					e.leases++
					f := e.snapshotLocked(false)
					e.mu.Unlock()
					r.mu.Unlock()
					if closeErr := doc.Close(); closeErr != nil {
						f.Release()
						return nil, errors.Join(fmt.Errorf("session: close redundant handle for %q: %w", path, closeErr), r.Close(f.ID))
					}
					return f, nil
				}
			}
			e.mu.Unlock()
		}
		if transitioning != nil {
			r.mu.Unlock()

			// Keep the candidate descriptor and its captured identity alive while
			// the matching entry changes generation. Once the barrier clears,
			// restart the registry scan and compare that same candidate identity
			// with the newly retained descriptors. The path may now name a
			// different file, so returning Get(entry.id) here would be unsafe.
			transitioning.mu.Lock()
			for (transitioning.transition || transitioning.releasing) && !transitioning.closing {
				transitioning.cond.Wait()
			}
			transitioning.mu.Unlock()
			continue
		}
		if r.openCount >= r.maxOpen {
			limit := r.maxOpen
			r.mu.Unlock()
			return nil, errors.Join(fmt.Errorf("%w (%d)", ErrOpenFileLimit, limit), doc.Close())
		}
		if r.seq == math.MaxInt64 {
			r.mu.Unlock()
			return nil, errors.Join(ErrFileIDSequenceExhausted, doc.Close())
		}

		r.seq++
		e := newEntry(fmt.Sprintf("f%d", r.seq), path, doc, candidateInfo)
		e.mu.Lock()
		e.startIndexingLocked(0)
		e.leases = 1
		f := e.snapshotLocked(false)
		e.mu.Unlock()
		r.files[e.id] = e
		r.openCount++
		r.mu.Unlock()
		return f, nil
	}
}

func (r *Registry) finishOpening() {
	r.mu.Lock()
	if r.opening > 0 {
		r.opening--
	}
	if r.stopping && r.opening == 0 && r.openingDone != nil {
		close(r.openingDone)
		r.openingDone = nil
	}
	r.mu.Unlock()
}

// Get acquires a read-only operation lease for id.
func (r *Registry) Get(id string) (*File, bool) {
	return r.get(id, false, false)
}

func (r *Registry) get(id string, edit, recovery bool) (*File, bool) {
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return nil, false
	}
	e, ok := r.files[id]
	if !ok || e.owners == 0 && !recovery {
		r.mu.Unlock()
		return nil, false
	}
	e.mu.Lock()
	r.mu.Unlock()
	for e.transition && !e.closing {
		e.cond.Wait()
	}
	if e.closing || e.releasing || e.id != id || e.doc == nil {
		e.mu.Unlock()
		return nil, false
	}
	e.leases++
	if edit {
		e.editLeases++
	}
	f := e.snapshotLocked(false)
	e.mu.Unlock()
	if edit {
		f.entry.editMu.Lock()
		f.editLocked = true
		f.Edit = f.entry.edit
	}
	return f, true
}

// IsCurrentGeneration performs a non-blocking lifecycle-barrier check without
// acquiring a lease. Callers that publish service-owned work while holding
// their own registry mutex use this as the second half of a handshake:
// barriers established before this check are rejected, while barriers
// established afterwards must wait for that same service mutex before their
// cancellation pass can complete.
func (r *Registry) IsCurrentGeneration(id string, generation uint64) bool {
	if r == nil || generation == 0 {
		return false
	}
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return false
	}
	e, ok := r.files[id]
	if !ok || e.owners == 0 {
		r.mu.Unlock()
		return false
	}
	e.mu.Lock()
	r.mu.Unlock()
	current := !e.transition && !e.closing && !e.releasing && e.doc != nil && e.generation == generation
	e.mu.Unlock()
	return current
}

// UnsavedEditPaths returns the original open path of each live session whose
// latest completed edit lease left unsaved changes. It performs no file I/O.
func (r *Registry) UnsavedEditPaths() []string {
	r.mu.Lock()
	var paths []string
	for _, e := range r.files {
		if e.editStatus.Load() == unsavedEdits {
			paths = append(paths, e.path)
		}
	}
	r.mu.Unlock()
	slices.Sort(paths)
	return paths
}

// GetEdit acquires an operation lease and the file's staging lock.
func (r *Registry) GetEdit(id string) (*File, bool) {
	return r.get(id, true, false)
}

// GetRecovery is for inspecting or discarding staged memory only. It does
// not imply authority to read the retained document.
func (r *Registry) GetRecovery(id string) (*File, bool) {
	return r.get(id, true, true)
}

// Paths returns stable path spellings for the currently registered sessions.
func (r *Registry) Paths() []string {
	r.mu.Lock()
	entries := make([]*entry, 0, len(r.files))
	for _, e := range r.files {
		entries = append(entries, e)
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		e.mu.Lock()
		if !e.closing && e.doc != nil {
			paths = append(paths, e.path)
		}
		e.mu.Unlock()
	}
	r.mu.Unlock()
	return paths
}

func (e *entry) snapshotLocked(edit bool) *File {
	f := &File{
		ID:         e.id,
		Doc:        e.doc,
		Path:       e.path,
		Generation: e.generation,
		entry:      e,
		editLocked: edit,
	}
	if edit {
		f.Edit = e.edit
	}
	return f
}

// Wait for two follow polls to pass before scanning a growing file again.
// Size and identity alone cannot prove that earlier bytes are unchanged.
const growingFileIndexDelay = 3 * time.Second

// startIndexingLocked builds the sparse line index in the background.
func (e *entry) startIndexingLocked(delay time.Duration) {
	if e.doc.IndexDeferred() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	doc := e.doc
	e.cancelIndex = cancel
	e.indexWG.Go(func() {
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		}
		// StartIndexing records the terminal error for ResolveLine/retry.
		_ = doc.StartIndexing(ctx)
	})
}

func (e *entry) cancelIndexing() {
	if e == nil {
		return
	}
	e.mu.Lock()
	cancel := e.cancelIndex
	e.cancelIndex = nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
