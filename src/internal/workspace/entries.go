package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"novera/internal/paths"
)

// CreateFile creates an empty file (error if it already exists).
func (s *Service) CreateFile(rel string) (Entry, error) {
	return s.create(rel, false)
}

// CreateDir creates a directory (and any missing parents).
func (s *Service) CreateDir(rel string) (Entry, error) {
	return s.create(rel, true)
}

func (s *Service) create(rel string, dir bool) (Entry, error) {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	root := s.Root()
	abs, err := paths.ResolveEntry(root, rel)
	if err != nil {
		return Entry{}, err
	}
	if _, err := os.Lstat(abs); err == nil {
		return Entry{}, fmt.Errorf("%s already exists: %w", rel, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Entry{}, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return Entry{}, err
	}
	if dir {
		if err := os.Mkdir(abs, 0o755); err != nil {
			return Entry{}, err
		}
	} else {
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return Entry{}, err
		}
		_ = f.Close()
	}
	st, _ := os.Stat(abs)
	return Entry{Name: filepath.Base(abs), Path: rel, IsDir: dir, Size: sizeOf(st), ModTime: modOf(st)}, nil
}

// Rename moves an entry within the workspace without replacing a destination.
func (s *Service) Rename(fromRel, toRel string) error {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	return s.renameLocked(fromRel, toRel)
}

func (s *Service) renameLocked(fromRel, toRel string) error {
	root := s.Root()
	fromAbs, err := paths.ResolveEntry(root, fromRel)
	if err != nil {
		return err
	}
	toAbs, err := paths.ResolveEntry(root, toRel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(toAbs), 0o755); err != nil {
		return err
	}
	if err := assertContainedReal(root, filepath.Dir(fromAbs)); err != nil {
		return err
	}
	if err := assertContainedReal(root, filepath.Dir(toAbs)); err != nil {
		return err
	}
	s.releaseEntryReader(fromRel)
	return s.withReleasedWatches(fromAbs, func() error { return renameNoReplace(fromAbs, toAbs) })
}

func (s *Service) withReleasedWatches(path string, mutate func() error) error {
	if w, ok := s.selfWrite.(interface{ ReleaseWatches(string) func() }); ok {
		defer w.ReleaseWatches(path)()
	}
	return mutate()
}
