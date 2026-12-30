package watcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Run the native reader in a child so even a deadlock in the Windows
// backend releases all handles and writers before the parent cleans up.
func TestWatchDuringEventStorm(t *testing.T) {
	if testing.Short() {
		t.Skip("Windows filesystem stress test")
	}
	if os.Getenv("NOVERA_WATCHER_BURST_CHILD") == "1" {
		runEventStorm(t)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestWatchDuringEventStorm$", "-test.timeout=35s")
	cmd.Env = append(os.Environ(), "NOVERA_WATCHER_BURST_CHILD=1", "TMP="+t.TempDir())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Windows watcher stress test: %v (%v)\n%s", err, ctx.Err(), output)
	}
}

func runEventStorm(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s := New(staticRoot(root))
	base, both := []string{"a/x"}, []string{"a/x", "b/y"}
	if err := s.Watch(base); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var writers sync.WaitGroup
	defer func() {
		close(stop)
		writers.Wait()
	}()
	for i := range 4 {
		writers.Go(func() {
			path := filepath.Join(root, "a", fmt.Sprintf("writer-%d", i))
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
					t.Error(err)
					return
				}
				if err := os.Remove(path); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	defer func() {
		if err := s.ServiceShutdown(); err != nil {
			t.Error(err)
		}
	}()
	for i := range 3000 {
		// Exercise reconstruction even when the native buffer keeps up.
		if i == 1500 {
			s.recordRuntimeError(s.generation, fsnotify.ErrEventOverflow)
		}
		for _, files := range [][]string{both, base} {
			if err := s.Watch(files); err != nil && !errors.Is(err, fsnotify.ErrEventOverflow) {
				t.Fatal(err)
			}
		}
	}
}
