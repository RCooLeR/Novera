package watcher

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"time"

	"github.com/fsnotify/fsnotify"

	"novera/internal/paths"
)

// FinishWrite starts the echo window at publication. A second save invalidates
// the earlier timer, including when the newer write is still in progress.
func FinishWrite(s *Service, abs, revision string) {
	if s == nil {
		return
	}
	key := fsKey(abs)
	s.mu.Lock()
	if _, pending := s.suppress[key]; !pending {
		s.mu.Unlock()
		return
	}
	until := time.Now().Add(selfWriteWindow)
	s.suppress[key] = until
	s.mu.Unlock()
	time.AfterFunc(selfWriteWindow, func() {
		s.mu.Lock()
		if s.suppress[key] != until {
			s.mu.Unlock()
			return
		}
		delete(s.suppress, key)
		watched := s.files[key] && !s.stopping
		s.mu.Unlock()
		if !watched {
			return
		}
		// Drop suppression before reading so later events are never lost.
		changed, removed := changedAfterSave(abs, revision)
		if changed {
			op := fsnotify.Write
			if removed {
				op = fsnotify.Remove
			}
			s.handle(fsnotify.Event{Name: abs, Op: op})
		}
	})
}

func changedAfterSave(path, expected string) (changed, removed bool) {
	const limit = 64 << 20
	st, err := os.Lstat(path)
	if err != nil {
		return true, errors.Is(err, os.ErrNotExist)
	}
	if expected == "" || !st.Mode().IsRegular() || st.Size() > limit {
		return true, false
	}
	f, err := os.Open(path)
	if err != nil {
		return true, errors.Is(err, os.ErrNotExist)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, st) {
		return true, false
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	return err != nil || n != st.Size() || hex.EncodeToString(h.Sum(nil)) != expected, false
}

// ReleaseWatches excludes Watch while Explorer moves a directory. A fresh
// renderer snapshot is needed afterwards even if the filesystem call fails.
func ReleaseWatches(s *Service, abs string) func() {
	if s == nil {
		return func() {}
	}
	s.lifecycleMu.Lock()
	s.mu.Lock()
	dropped := false
	for dir := range s.dirs {
		if _, err := paths.Rel(fsKey(abs), fsKey(dir)); err != nil || s.w == nil {
			continue
		}
		if err := s.w.Remove(dir); err == nil || errors.Is(err, fsnotify.ErrNonExistentWatch) {
			delete(s.dirs, dir)
			dropped = true
		}
	}
	s.mu.Unlock()
	return func() {
		s.lifecycleMu.Unlock()
		if dropped {
			emitRewatch()
		}
	}
}
