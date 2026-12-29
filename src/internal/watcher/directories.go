package watcher

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/fsnotify/fsnotify"
)

// Keep working watches even if another directory is missing or inaccessible.
// A missing parent needs a watch on its nearest existing ancestor so a branch
// switch back can restore the original watch without reopening the editor.
func syncDirectories(root string, backend watchBackend, dirs map[string]bool, byDir map[string][]watchCandidate) (map[string]bool, map[string]bool, error) {
	files := map[string]bool{}
	needed := map[string]bool{}
	waiting := map[string]bool{}
	var failures []error
	for dir, candidates := range byDir {
		watched, child, err := watchParent(root, backend, dirs, dir)
		if err != nil {
			for _, file := range candidates {
				failures = append(failures, fmt.Errorf("watch %q (parent %q): %w", file.rel, dir, err))
			}
			continue
		}
		needed[watched] = true
		if child != "" {
			waiting[fsKey(child)] = true
			continue
		}
		for _, file := range candidates {
			files[file.key] = true
		}
	}
	for dir := range dirs {
		if needed[dir] {
			continue
		}
		if err := backend.Remove(dir); err != nil && !errors.Is(err, fsnotify.ErrNonExistentWatch) {
			failures = append(failures, fmt.Errorf("stop watching directory %q: %w", dir, err))
			continue
		}
		delete(dirs, dir)
	}
	return files, waiting, errors.Join(failures...)
}

func watchParent(root string, backend watchBackend, dirs map[string]bool, dir string) (string, string, error) {
	var child string
	for !dirs[dir] {
		err := backend.Add(dir)
		if err == nil {
			dirs[dir] = true
			break
		}
		if !errors.Is(err, fs.ErrNotExist) || fsKey(dir) == fsKey(root) || filepath.Dir(dir) == dir {
			return "", "", err
		}
		child, dir = dir, filepath.Dir(dir)
	}
	return dir, child, nil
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
