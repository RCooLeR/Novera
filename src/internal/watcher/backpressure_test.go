package watcher

import (
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
)

// The Windows reader has to finish delivering notifications before it can
// acknowledge a request. Two unbuffered sends force the loop to handle the
// first notification before the backend can return.
type blockingBackend struct {
	*fakeWatchBackend
	onAdd    func(string)
	onRemove func(string)
	onClose  func()
}

func newBlockingBackend() *blockingBackend {
	w := newFakeWatchBackend()
	w.eventsCh = make(chan fsnotify.Event)
	w.errorsCh = make(chan error)
	return &blockingBackend{fakeWatchBackend: w}
}

func (w *blockingBackend) burst(path string) {
	for range 64 {
		w.eventsCh <- fsnotify.Event{Name: path, Op: fsnotify.Write}
	}
}

func (w *blockingBackend) Add(dir string) error {
	if w.onAdd != nil {
		w.onAdd(dir)
	}
	w.burst(dir)
	return w.fakeWatchBackend.Add(dir)
}

func (w *blockingBackend) Remove(dir string) error {
	if w.onRemove != nil {
		w.onRemove(dir)
	}
	w.burst(dir)
	return w.fakeWatchBackend.Remove(dir)
}

func (w *blockingBackend) Close() error {
	w.errorsCh <- fsnotify.ErrEventOverflow
	w.eventsCh <- fsnotify.Event{Name: "stale", Op: fsnotify.Remove}
	w.errorsCh <- fsnotify.ErrEventOverflow
	if w.onClose != nil {
		w.onClose()
	}
	return w.fakeWatchBackend.Close()
}

func awaitOperation(t *testing.T, result <-chan error, want error) {
	t.Helper()
	select {
	case err := <-result:
		if !errors.Is(err, want) {
			t.Fatalf("watcher operation returned %v, want %v", err, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watcher operation blocked on notification delivery")
	}
}

func runOperation(t *testing.T, fn func() error) {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- fn() }()
	awaitOperation(t, result, nil)
}

func TestWatchAndReleaseDrainNotificationsDuringDirectoryChanges(t *testing.T) {
	root := t.TempDir()
	w := newBlockingBackend()
	sink := newErrorSink()
	s := newService(staticRoot(root), func() (watchBackend, error) { return w, nil }, sink.report)
	file := filepath.Join(root, "keep")
	runOperation(t, func() error { return s.Watch([]string{"keep", "old/a"}) })

	// A save must be able to enter Suppress while both types of request
	// are in flight, including the Remove used by a workspace move.
	w.onAdd = func(string) { Suppress(s, file) }
	w.onRemove = w.onAdd
	runOperation(t, func() error { return s.Watch([]string{"keep", "new/b"}) })
	runOperation(t, func() error {
		release := ReleaseWatches(s, filepath.Join(root, "new"))
		release()
		return nil
	})
	s.mu.Lock()
	_, suppressed := s.suppress[fsKey(file)]
	s.mu.Unlock()
	if dirs := s.watchedDirs(); !suppressed || len(dirs) != 1 || !dirs[root] {
		t.Fatalf("suppressed = %v, remaining directories = %v", suppressed, dirs)
	}
	runOperation(t, s.ServiceShutdown)
	select {
	case err := <-sink.ch:
		t.Fatalf("shutdown reported a stale error: %v", err)
	default:
	}
}

func TestRebuildDrainsClosingAndRegisteringGenerations(t *testing.T) {
	root := t.TempDir()
	old, next := newBlockingBackend(), newBlockingBackend()
	sink := newErrorSink()
	current := old
	s := newService(staticRoot(root), func() (watchBackend, error) { return current, nil }, sink.report)
	retired := s.generation
	current = next
	runOperation(t, func() error {
		old.errorsCh <- fsnotify.ErrEventOverflow
		old.errorsCh <- fsnotify.ErrEventOverflow
		return nil
	})
	if err := receiveError(t, sink); !errors.Is(err, fsnotify.ErrEventOverflow) {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "src")
	next.onAdd = func(path string) {
		if path == dir {
			next.eventsCh <- fsnotify.Event{Name: dir, Op: fsnotify.Rename}
		}
	}
	files := []string{"src/main.go", "readme"}
	runOperation(t, func() error { return s.Watch(files) })
	if dirs := s.watchedDirs(); dirs[dir] || !dirs[root] {
		t.Fatalf("registration restored a dropped watch: %v", dirs)
	}
	next.onAdd = nil
	runOperation(t, func() error { return s.Watch(files) })
	s.handleGeneration(retired, fsnotify.Event{Name: dir, Op: fsnotify.Remove})
	s.recordRuntimeError(retired, fsnotify.ErrEventOverflow)
	if !s.watchedDirs()[dir] || s.watchFailure() != nil {
		t.Fatal("stale generation invalidated the replacement")
	}
	runOperation(t, s.ServiceShutdown)
	if len(sink.ch) != 0 {
		t.Fatal("reported a duplicate or stale overflow")
	}
}

func TestOverflowDuringReplacementRegistrationStaysLatched(t *testing.T) {
	w := newBlockingBackend()
	sink := newErrorSink()
	backend := w
	s := newService(staticRoot(t.TempDir()), func() (watchBackend, error) { return backend, nil }, sink.report)
	w.errorsCh <- fsnotify.ErrEventOverflow
	_ = receiveError(t, sink)
	next := newBlockingBackend()
	next.onAdd = func(string) { next.errorsCh <- fsnotify.ErrEventOverflow }
	backend = next
	result := make(chan error, 1)
	go func() { result <- s.Watch([]string{"a"}) }()
	awaitOperation(t, result, fsnotify.ErrEventOverflow)
	if err := receiveError(t, sink); !errors.Is(err, fsnotify.ErrEventOverflow) {
		t.Fatal(err)
	}
	backend = newBlockingBackend()
	runOperation(t, func() error { return s.Watch([]string{"a"}) })
	_, _, closes := next.snapshot()
	if closes != 1 {
		t.Fatalf("failed candidate closed %d times", closes)
	}
	runOperation(t, s.ServiceShutdown)
}

func TestShutdownDuringAddKeepsDraining(t *testing.T) {
	w := newBlockingBackend()
	entered, proceed := make(chan struct{}), make(chan struct{})
	w.onAdd = func(string) {
		close(entered)
		<-proceed
	}
	s := newService(staticRoot(t.TempDir()), func() (watchBackend, error) { return w, nil }, nil)
	watch, shutdown := make(chan error, 1), make(chan error, 1)
	go func() { watch <- s.Watch([]string{"a"}) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("Add never started")
	}
	go func() { shutdown <- s.ServiceShutdown() }()
	waitForWatcherStopping(t, s)
	close(proceed)
	awaitOperation(t, watch, ErrStopped)
	awaitOperation(t, shutdown, nil)
}

func TestLostCloseAcknowledgementDoesNotBlockReplacement(t *testing.T) {
	root := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		old := newBlockingBackend()
		release := make(chan struct{})
		old.onClose = func() { <-release }
		defer close(release)
		backend := old
		sink := newErrorSink()
		s := newService(staticRoot(root), func() (watchBackend, error) { return backend, nil }, sink.report)
		defer s.ServiceShutdown()
		old.errorsCh <- fsnotify.ErrEventOverflow
		_ = receiveError(t, sink)
		backend = newBlockingBackend()
		if err := s.Watch(nil); err == nil || !errors.Is(err, receiveError(t, sink)) {
			t.Fatalf("expected a reported teardown timeout, got %v", err)
		}
		if s.w != backend || s.watchFailure() != nil {
			t.Fatal("lost acknowledgement prevented recovery")
		}
	})
}
