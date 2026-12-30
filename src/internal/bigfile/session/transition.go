package session

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Reopen reloads the document from disk under the same id.
func (r *Registry) Reopen(id string) (*File, error) {
	transition, err := r.BeginTransition(id)
	if err != nil {
		return nil, err
	}
	return transition.Reopen(false)
}

// ReopenIfClean reloads only when no edits are staged.
func (r *Registry) ReopenIfClean(id string) (*File, error) {
	transition, err := r.BeginTransition(id)
	if err != nil {
		return nil, err
	}
	return transition.Reopen(true)
}

// Transition is a two-phase refresh barrier. BeginTransition immediately
// blocks new leases; callers may then close registration in service-owned job
// systems, cancel existing work, and only afterwards wait for leases to drain.
type Transition struct {
	entry    *entry
	id       string
	once     sync.Once
	encoding *encodingChange
}

func (r *Registry) BeginTransition(id string) (*Transition, error) {
	return r.beginTransition(id, nil)
}

func (r *Registry) beginTransition(id string, encoding *encodingChange) (*Transition, error) {
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return nil, ErrRegistryStopped
	}
	e, ok := r.files[id]
	if !ok || e.owners == 0 {
		r.mu.Unlock()
		return nil, fmt.Errorf("%w %q", ErrUnknownFile, id)
	}
	e.mu.Lock()
	owners := e.owners
	r.mu.Unlock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, fmt.Errorf("%w %q", ErrFileClosing, id)
	}
	if e.transition {
		return nil, fmt.Errorf("%w for %q", ErrTransitioning, id)
	}
	if encoding != nil {
		if err := encoding.validate(e, owners); err != nil {
			return nil, err
		}
	}
	e.transition = true
	e.cond.Broadcast()
	return &Transition{entry: e, id: id, encoding: encoding}, nil
}

// HasUnsavedEdits lets refresh reject known conflicts before cancelling work.
// Reopen still checks the final edit state after outstanding leases drain.
func (t *Transition) HasUnsavedEdits() bool {
	return t.entry.editStatus.Load() == unsavedEdits
}

// Abort releases an unused transition. It is idempotent.
func (t *Transition) Abort() {
	if t == nil || t.entry == nil {
		return
	}
	t.once.Do(func() {
		t.entry.mu.Lock()
		if t.entry.transition {
			t.entry.transition = false
			t.entry.cond.Broadcast()
		}
		t.entry.mu.Unlock()
	})
}

// Reopen drains old leases and installs one new generation. The returned File
// is the caller's lease on that generation.
func (t *Transition) Reopen(requireClean bool) (result *File, retErr error) {
	if t == nil || t.entry == nil {
		return nil, ErrInvalidTransition
	}
	ran := false
	t.once.Do(func() {
		ran = true
		result, retErr = t.reopen(requireClean)
	})
	if !ran {
		return nil, ErrInvalidTransition
	}
	return result, retErr
}

func (t *Transition) reopen(requireClean bool) (*File, error) {
	e := t.entry
	clearTransition := func() {
		e.mu.Lock()
		if e.transition {
			e.transition = false
			e.cond.Broadcast()
		}
		e.mu.Unlock()
	}

	e.mu.Lock()
	for e.leases > 0 && !e.closing {
		e.cond.Wait()
	}
	if e.closing {
		e.transition = false
		e.cond.Broadcast()
		e.mu.Unlock()
		return nil, fmt.Errorf("%w %q", ErrFileClosing, t.id)
	}
	if requireClean || t.encoding != nil {
		e.editMu.Lock()
		dirty := e.edit.HasEdits() && !e.edit.SavedCopy()
		prepared := e.edit != nil
		e.editMu.Unlock()
		if t.encoding != nil && prepared {
			e.transition = false
			e.cond.Broadcast()
			e.mu.Unlock()
			return nil, errEncodingEditSession
		}
		if dirty {
			e.transition = false
			e.cond.Broadcast()
			e.mu.Unlock()
			return nil, ErrStagedEdits
		}
	}
	if e.generation >= MaxBridgeFileGeneration {
		e.transition = false
		e.cond.Broadcast()
		e.mu.Unlock()
		return nil, fmt.Errorf("%w for %q", ErrFileGenerationExhausted, t.id)
	}
	path := e.path
	oldGeneration := e.generation
	e.mu.Unlock()

	doc, err := t.openDocument(path)
	if err != nil {
		clearTransition()
		return nil, err
	}
	identity, err := doc.OpenedFileInfo()
	if err != nil {
		clearTransition()
		return nil, errors.Join(fmt.Errorf("session: stat reopened file %q: %w", path, err), doc.Close())
	}

	e.mu.Lock()
	if e.closing {
		e.transition = false
		e.cond.Broadcast()
		e.mu.Unlock()
		_ = doc.Close()
		return nil, fmt.Errorf("%w %q", ErrFileClosing, t.id)
	}
	cancel := e.cancelIndex
	e.cancelIndex = nil
	old := e.doc
	var delay time.Duration
	if old != nil && e.identity != nil && identity.Size() > old.Size() && os.SameFile(e.identity, identity) {
		delay = growingFileIndexDelay
	}
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	e.indexWG.Wait()
	if old != nil {
		_ = old.Close()
	}

	e.mu.Lock()
	if e.closing {
		e.doc = nil
		e.transition = false
		e.cond.Broadcast()
		e.mu.Unlock()
		_ = doc.Close()
		return nil, fmt.Errorf("%w %q", ErrFileClosing, t.id)
	}
	e.doc = doc
	e.identity = identity
	e.editMu.Lock()
	e.edit = nil
	e.editStatus.Store(noEdits)
	e.editMu.Unlock()
	e.generation = oldGeneration + 1
	e.startIndexingLocked(delay)
	e.leases = 1
	f := e.snapshotLocked(false)
	e.transition = false
	e.cond.Broadcast()
	e.mu.Unlock()
	return f, nil
}
