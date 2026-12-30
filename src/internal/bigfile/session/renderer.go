package session

import (
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
)

// HasOpenIdentity checks retained descriptor identities without opening paths.
func (r *Registry) HasOpenIdentity(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.files {
		e.mu.Lock()
		match := e.identity != nil && os.SameFile(e.identity, info)
		e.mu.Unlock()
		if match {
			return true
		}
	}
	return false
}

func (r *Registry) StagedIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for id, e := range r.files {
		if e.editStatus.Load() != noEdits {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// A release blocks further owners before the service cancels old jobs.
// Only outstanding edit leases can change the decision to retain staged data.
type Release struct {
	id    string
	entry *entry
}

func (h Release) ID() string { return h.id }

func (r *Registry) ResetRenderer() ([]Release, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return nil, ErrRegistryStopped
	}
	r.renderer++
	var releases []Release
	for id, e := range r.files {
		releases = append(releases, beginReleaseLocked(id, e))
	}
	return releases, nil
}

func beginReleaseLocked(id string, e *entry) Release {
	e.mu.Lock()
	e.releasing = true
	e.owners = 0
	e.mu.Unlock()
	return Release{id: id, entry: e}
}

func (r *Registry) ReleaseOwner(id string) (*Release, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return nil, ErrRegistryStopped
	}
	e, ok := r.files[id]
	if !ok || e.owners == 0 {
		return nil, fmt.Errorf("%w %q", ErrUnknownFile, id)
	}
	if e.owners > 1 {
		e.owners--
		return nil, nil
	}
	h := beginReleaseLocked(id, e)
	return &h, nil
}

// FinishRelease moves a dirty session to a fresh, recovery-only ID. No file
// reads are needed. Only a subsequent identity-checked Open can adopt it.
func (r *Registry) FinishRelease(h Release, moved func(string, string)) (*CloseHandle, error) {
	e := h.entry
	e.mu.Lock()
	for e.editLeases > 0 && !e.closing {
		e.cond.Wait()
	}
	e.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return nil, ErrRegistryStopped
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.releasing || r.files[h.id] != e {
		return nil, ErrInvalidTransition
	}
	e.releasing = false
	e.cond.Broadcast()
	if e.editStatus.Load() == unsavedEdits {
		if r.seq == math.MaxInt64 {
			return nil, ErrFileIDSequenceExhausted
		}
		delete(r.files, h.id)
		r.seq++
		e.id = fmt.Sprintf("f%d", r.seq)
		moved(h.id, e.id)
		r.files[e.id] = e
		return nil, nil
	}
	return r.detachLocked(h.id, e), nil
}

// CloseDiscarded releases only a still-unowned clean entry. A racing Open
// can take ownership without having its new handle closed by the discard.
func (r *Registry) CloseDiscarded(id string) *CloseHandle {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.files[id]
	if e == nil || e.owners != 0 || e.releasing || e.editStatus.Load() != noEdits {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return r.detachLocked(id, e)
}

func (r *Registry) detachLocked(id string, e *entry) *CloseHandle {
	e.closing = true
	delete(r.files, id)
	e.cond.Broadcast()
	if e.cancelIndex != nil {
		e.cancelIndex()
	}
	return r.newCloseHandleLocked(e, id)
}

var errRendererChanged = errors.New("the large-file renderer changed while opening the file")
