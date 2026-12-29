package workspace

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"novera/internal/artifacts"
	"novera/internal/jobs"
)

// Cancel synchronously under mu, before exposing another workspace generation.
// context.AfterFunc would leave a window for an old job to continue after Open.
func (s *Service) cancelOperationsLocked() {
	for _, cancel := range s.operations {
		cancel()
	}
	s.operations = nil
}

// Register the caller-derived context against the same workspace snapshot
// used for the scan. Parent cancellation, deadlines and values pass through.
func (s *Service) beginOperation(parent context.Context) (context.Context, context.CancelFunc, string, uint64) {
	ctx, cancel := context.WithCancel(parent)
	key := ctx.Done()
	s.mu.Lock()
	if s.operations == nil {
		s.operations = make(map[<-chan struct{}]context.CancelFunc)
	}
	s.operations[key] = cancel
	root, generation := s.root, s.rootGeneration
	s.mu.Unlock()

	finish := func() {
		cancel()
		s.mu.Lock()
		delete(s.operations, key)
		s.mu.Unlock()
	}
	return ctx, finish, root, generation
}

func (w transformWorkspace) runTracked(parent context.Context, kind, title string, fn func(context.Context) error) error {
	return w.service.runTracked(parent, kind, title, func(ctx context.Context) error {
		if err := w.validate(); err != nil {
			return err
		}
		return fn(ctx)
	})
}

// runTracked runs a long data-tool operation with a job-owned cancellation
// context. Producers must poll the context before acquisition and publication.
func (s *Service) runTracked(parent context.Context, kind, title string, fn func(context.Context) error) error {
	ctx, cancel, _, _ := s.beginOperation(parent)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.jobs == nil {
		err := fn(ctx)
		if errors.Is(err, errArtifactWarning) {
			return nil
		}
		return err
	}
	id := jobs.Start(s.jobs, kind, title, cancel)
	status, msg := jobs.StatusFailed, "Operation interrupted"
	defer func() { jobs.Finish(s.jobs, id, status, msg) }()
	err := fn(ctx)
	if errors.Is(err, errArtifactWarning) {
		jobs.Append(s.jobs, id, err.Error())
		err = nil
	}
	if err != nil {
		msg = err.Error()
		if errors.Is(err, context.Canceled) {
			status = jobs.StatusCanceled
		}
	} else {
		status, msg = jobs.StatusSuccess, ""
	}
	return err
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

var errArtifactWarning = errors.New("Output saved, but artifact registration failed. Check the workspace artifact registry.")

func (w transformWorkspace) registerArtifact(kind, outRel string, sources []string) error {
	s := w.service
	if s.arts == nil || strings.TrimSpace(outRel) == "" {
		return nil
	}
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	if w.validate() != nil {
		return errArtifactWarning
	}
	_, err := s.arts.CreateArtifact(artifacts.Artifact{Kind: kind, Title: filepath.Base(outRel), Path: outRel, Sources: sources, Tool: "data-tools"})
	if err != nil {
		return errArtifactWarning
	}
	return nil
}
