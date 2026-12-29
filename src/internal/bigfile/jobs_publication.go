package bigfile

import (
	"context"
	"errors"

	"novera/internal/bigfile/fileio"
)

type serviceJobPublicationBoundary func(func() (bool, error)) error

type serviceJobPublicationContextKey struct{}
type serviceJobIdentityContextKey struct{}

func serviceJobID(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	id, ok := ctx.Value(serviceJobIdentityContextKey{}).(string)
	return id, ok && id != ""
}

// commit serializes an in-memory job result with cancellation. It is used for
// exact edit preparation: cancellation first prevents session installation;
// installation first makes a later cancel stale.
func (manager *jobManager) commit(jobID string, install func() bool) bool {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	job := manager.active
	if job == nil || job.id != jobID || job.cancelRequested || job.ctx.Err() != nil {
		return false
	}
	if install == nil || !install() {
		return false
	}
	job.committed = true
	return true
}

// publishOutput serializes the irreversible publication point with every
// cancellation path. Cancellation that wins the lock prevents publication;
// publication that wins makes a later cancel stale. The bool returned by
// publish records whether the complete final output became visible even when a
// later durability step returned an error.
func (manager *jobManager) publishOutput(jobID string, publish func() (bool, error)) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	job := manager.active
	if job == nil || job.id != jobID || job.cancelRequested || job.ctx.Err() != nil {
		return errors.Join(ErrJobCancelled, context.Canceled)
	}
	published, err := publish()
	if manager.afterOutputPublication != nil {
		manager.afterOutputPublication(jobID, err)
	}
	if published {
		job.committed = true
	}
	return err
}

// publishAtomicOutput owns AtomicOutput's final-name publication point. A
// successful publication, or PublicationError evidence that an artifact may
// already be visible, makes cancellation stale for the remainder of the job.
func (manager *jobManager) publishAtomicOutput(jobID string, publish func() error) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	job := manager.active
	if job == nil || job.id != jobID || job.cancelRequested || job.ctx.Err() != nil {
		return errors.Join(ErrJobCancelled, context.Canceled)
	}
	err := publish()
	if manager.afterOutputPublication != nil {
		manager.afterOutputPublication(jobID, err)
	}
	var publication *fileio.PublicationError
	if err == nil || errors.As(err, &publication) {
		job.committed = true
	}
	return err
}

func publishServiceJobOutput(ctx context.Context, publish func() (bool, error)) error {
	if publish == nil {
		return errors.New("output publication callback is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if boundary, ok := ctx.Value(serviceJobPublicationContextKey{}).(serviceJobPublicationBoundary); ok && boundary != nil {
		return boundary(publish)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := publish()
	return err
}
