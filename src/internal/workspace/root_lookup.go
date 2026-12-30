package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type rootLookup struct {
	path string
	info os.FileInfo
	err  error
}

// Resolve symlinks once so containment and watch events use one canonical path.
func resolveRoot(dir string) rootLookup {
	path, err := filepath.Abs(dir)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return rootLookup{err: err}
	}
	info, err := os.Lstat(path)
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s is not a directory", path)
	}
	return rootLookup{path: path, info: info, err: err}
}

// Some Windows filesystem calls cannot be interrupted. Limit outstanding
// lookups and let only the waiting caller publish a result under transitionMu.
func (s *Service) lookupRoot(ctx context.Context, dir string, resolve func(string) rootLookup) rootLookup {
	if err := ctx.Err(); err != nil {
		return rootLookup{err: err}
	}
	if s.rootProbes == nil {
		s.rootProbes = make(chan struct{}, 2)
	}
	probes := s.rootProbes
	select {
	case probes <- struct{}{}:
	default:
		return rootLookup{err: errors.New("previous folder checks are still waiting for the filesystem")}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	done := make(chan rootLookup, 1)
	go func() {
		result := resolve(dir)
		<-probes
		done <- result
	}()
	select {
	case result := <-done:
		if ctx.Err() == nil {
			return result
		}
	case <-ctx.Done():
	}
	return rootLookup{err: fmt.Errorf("checking folder: %w", ctx.Err())}
}
