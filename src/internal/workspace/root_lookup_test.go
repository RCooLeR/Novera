package workspace

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCancelledRestoreCannotReplaceNextFolder(t *testing.T) {
	s := New()
	slow, next := t.TempDir(), t.TempDir()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, err := s.openRoot(ctx, slow, func(path string) rootLookup {
			result := resolveRoot(path)
			close(started)
			<-release
			return result
		})
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled restore returned %v", err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("cancelled lookup still holds the workspace")
	}
	info, err := s.Open(next)
	close(release)
	if err != nil || info.Root == "" || s.Current() != info {
		t.Fatalf("next folder: %v, %v, current %v", info, err, s.Current())
	}
}

func TestRestoreBoundsUnavailableFolders(t *testing.T) {
	s := New()
	release := make(chan struct{})
	defer close(release)
	for range 2 {
		ctx, cancel := context.WithCancel(context.Background())
		_, err := s.openRoot(ctx, "waiting", func(string) rootLookup {
			cancel()
			<-release
			return rootLookup{}
		})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled lookup: %v", err)
		}
	}
	if _, err := s.Open(t.TempDir()); err == nil || s.Current().IsOpen {
		t.Fatal("unbounded probes allowed")
	}
}
