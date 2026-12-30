package watcher

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/fsnotify/fsnotify"
)

// Keep working watches even if another directory is missing or inaccessible.
// A missing parent needs a watch on its nearest existing ancestor so a branch
// switch back can restore the original watch without reopening the editor.
func (s *Service) updateWatches(root string, byDir map[string][]watchCandidate, failures []error) error {
	// lifecycleMu pins the backend. Announce files before Add can deliver
	// events so a concurrent save can also suppress its own changes.
	files := map[string]bool{}
	for _, candidates := range byDir {
		for _, file := range candidates {
			files[file.key] = true
		}
	}
	s.mu.Lock()
	s.files = files
	s.waiting = map[string]bool{}
	s.mu.Unlock()

	needed := map[string]bool{}
	for dir, candidates := range byDir {
		if err := s.watchFailure(); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		watched, child, err := s.watchParent(root, dir)
		if child != "" || err != nil {
			s.mu.Lock()
			for _, file := range candidates {
				delete(s.files, file.key)
			}
			s.mu.Unlock()
		}
		if err != nil {
			for _, file := range candidates {
				failures = append(failures, fmt.Errorf("watch %q (parent %q): %w", file.rel, dir, err))
			}
			continue
		}
		needed[watched] = true
		if child != "" {
			s.waitForChild(child)
		}
	}
	for dir := range s.watchedDirs() {
		if needed[dir] {
			continue
		}
		if err := s.watchFailure(); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		if err := s.removeDirectory(dir); err != nil {
			failures = append(failures, fmt.Errorf("stop watching directory %q: %w", dir, err))
		}
	}
	result := errors.Join(failures...)
	if result != nil {
		s.report(result)
	}
	return errors.Join(result, s.watchFailure())
}

func (s *Service) watchFailure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.stopped {
		return ErrStopped
	}
	return s.runtimeErr
}

func (s *Service) watchedDirs() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.dirs)
}

func (s *Service) removeDirectory(dir string) error {
	if err := s.w.Remove(dir); err != nil && !errors.Is(err, fsnotify.ErrNonExistentWatch) {
		return err
	}
	s.mu.Lock()
	delete(s.dirs, dir)
	s.mu.Unlock()
	return nil
}

func (s *Service) watchParent(root, dir string) (string, string, error) {
	var child string
	for {
		// A rename can arrive before Add returns. Reserve the entry first
		// so the event can invalidate it without a later snapshot restoring it.
		s.mu.Lock()
		exists := s.dirs[dir]
		s.dirs[dir] = true
		s.mu.Unlock()
		if exists {
			return dir, child, nil
		}
		err := s.w.Add(dir)
		if err == nil {
			return dir, child, nil
		}
		s.mu.Lock()
		delete(s.dirs, dir)
		s.mu.Unlock()
		if !errors.Is(err, fs.ErrNotExist) || fsKey(dir) == fsKey(root) || filepath.Dir(dir) == dir {
			return "", "", err
		}
		child, dir = dir, filepath.Dir(dir)
	}
}

func (s *Service) waitForChild(child string) {
	key := fsKey(child)
	s.mu.Lock()
	s.waiting[key] = true
	s.mu.Unlock()
	// The child may already have returned between the failed Add and
	// registering the ancestor. Consume that transition just like a Create.
	if info, err := os.Lstat(child); err == nil && info.IsDir() {
		s.mu.Lock()
		rewatch := s.directoryChangedLocked(key, fsnotify.Create)
		s.mu.Unlock()
		if rewatch {
			emitRewatch()
		}
	}
}

// fsnotify drops the registration when a watched directory moves or vanishes.
// Consume each transition once, before asking the renderer for fresh tab paths.
func (s *Service) directoryChangedLocked(key string, op fsnotify.Op) bool {
	if op&fsnotify.Create != 0 && s.waiting[key] {
		delete(s.waiting, key)
		return true
	}
	if op&(fsnotify.Remove|fsnotify.Rename) != 0 {
		for dir := range s.dirs {
			if fsKey(dir) == key {
				delete(s.dirs, dir)
				return true
			}
		}
	}
	return false
}
