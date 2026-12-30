package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// CloseHandle owns the detached second half of Close. Finish waits for every
// existing lease/transition, joins the indexer, and closes the exact retained
// descriptor. It is safe to call concurrently or repeatedly.
type CloseHandle struct {
	registry *Registry
	entry    *entry
	id       string
	once     sync.Once
	err      error
}

func (r *Registry) newCloseHandleLocked(e *entry, id string) *CloseHandle {
	h := &CloseHandle{registry: r, entry: e, id: id}
	r.closing[h] = struct{}{}
	return h
}

// BeginClose releases one Open. A nil handle and nil error mean another
// owner still needs this session. Only the final close detaches the ID and
// rejects new leases before the service cancels registered work.
func (r *Registry) BeginClose(id string) (*CloseHandle, error) {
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
	e.owners--
	if e.owners > 0 {
		r.mu.Unlock()
		return nil, nil
	}
	e.mu.Lock()
	e.closing = true
	delete(r.files, id)
	e.cond.Broadcast()
	e.mu.Unlock()
	h := r.newCloseHandleLocked(e, id)
	r.mu.Unlock()
	e.cancelIndexing()
	return h, nil
}

func (h *CloseHandle) Finish() error {
	if h == nil || h.entry == nil {
		return ErrInvalidTransition
	}
	h.once.Do(func() {
		defer h.releaseOpenSlot()
		e := h.entry
		e.mu.Lock()
		for e.leases > 0 || e.transition {
			e.cond.Wait()
		}
		doc := e.doc
		e.doc = nil
		e.editMu.Lock()
		e.edit = nil
		e.editMu.Unlock()
		e.mu.Unlock()

		e.indexWG.Wait()
		if doc != nil {
			h.err = doc.Close()
		}
	})
	return h.err
}

func (h *CloseHandle) releaseOpenSlot() {
	if h.registry == nil {
		return
	}
	h.registry.mu.Lock()
	if h.registry.openCount > 0 {
		h.registry.openCount--
	}
	delete(h.registry.closing, h)
	h.registry.mu.Unlock()
}

func (r *Registry) Close(id string) error {
	h, err := r.BeginClose(id)
	if err != nil || h == nil {
		return err
	}
	return h.Finish()
}

// BeginShutdown raises an irreversible admission barrier, detaches every ID,
// synchronously cancels all indexers, and starts bounded lease-drain workers.
// The returned channel closes only after retained descriptors and opens that
// were already in flight have settled.
func (r *Registry) BeginShutdown() <-chan struct{} {
	r.mu.Lock()
	if r.stopping {
		done := r.shutdownDone
		r.mu.Unlock()
		return done
	}
	r.stopping = true
	r.shutdownDone = make(chan struct{})
	done := r.shutdownDone

	openDone := make(chan struct{})
	if r.opening == 0 {
		close(openDone)
	} else {
		r.openingDone = openDone
	}
	for id, e := range r.files {
		e.mu.Lock()
		e.closing = true
		e.cond.Broadcast()
		e.mu.Unlock()
		r.newCloseHandleLocked(e, id)
		delete(r.files, id)
	}
	handles := make([]*CloseHandle, 0, len(r.closing))
	for h := range r.closing {
		handles = append(handles, h)
	}
	r.mu.Unlock()

	for _, h := range handles {
		h.entry.cancelIndexing()
	}

	go func() {
		errs := make(chan error, len(handles))
		var wg sync.WaitGroup
		for _, h := range handles {
			h := h
			wg.Go(func() {
				if err := h.Finish(); err != nil {
					errs <- err
				}
			})
		}
		wg.Wait()
		<-openDone
		close(errs)
		var shutdownErr error
		for err := range errs {
			shutdownErr = errors.Join(shutdownErr, err)
		}
		r.mu.Lock()
		r.shutdownErr = shutdownErr
		close(done)
		r.mu.Unlock()
	}()
	return done
}

// Shutdown begins irreversible shutdown and waits only as long as ctx permits.
// Drain workers continue after a deadline so released leases are still closed.
func (r *Registry) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	done := r.BeginShutdown()
	select {
	case <-done:
		r.mu.Lock()
		err := r.shutdownErr
		r.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Registry) CloseAll(ctx context.Context) error { return r.Shutdown(ctx) }
