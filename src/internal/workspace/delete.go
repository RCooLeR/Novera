package workspace

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"time"

	"novera/internal/paths"
)

type deleteReview struct {
	rel     string
	token   string
	entry   os.FileInfo
	expires time.Time
}

var errDeleteChanged = errors.New("the item changed or the deletion review expired. Refresh the tree and review it again")

// PrepareDelete checks the kind shown in Explorer before enabling confirmation.
// Keep only metadata while the dialog is open, so no handle locks the file.
func (s *Service) PrepareDelete(rel string, isDir bool) (string, error) {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	s.deleteReview = nil
	dir, name, err := openDeleteParent(s.Root(), rel)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	entry, err := dir.Lstat(name)
	if err != nil {
		return "", err
	}
	// SameFile also materializes a lazy file ID on Windows. Do this before
	// the dialog opens, while the observed entry is still at this path.
	if entry.IsDir() != isDir || !os.SameFile(entry, entry) {
		return "", errDeleteChanged
	}
	review := &deleteReview{rel: rel, token: rand.Text(), entry: entry, expires: time.Now().Add(5 * time.Minute)}
	s.deleteReview = review
	return review.token, nil
}

// Delete consumes a review for this workspace incarnation and checks the entry
// again. Only a reviewed folder permits recursive removal.
func (s *Service) Delete(rel, token string) error {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	review := s.deleteReview
	if review == nil || review.rel != rel || review.token != token {
		return errDeleteChanged
	}
	s.deleteReview = nil
	if !time.Now().Before(review.expires) {
		return errDeleteChanged
	}

	s.releaseEntryReader(rel)
	dir, name, err := openDeleteParent(s.Root(), rel)
	if err != nil {
		return err
	}
	defer dir.Close()
	current, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	seen := review.entry
	if current.Mode() != seen.Mode() || current.Size() != seen.Size() ||
		!current.ModTime().Equal(seen.ModTime()) || !os.SameFile(seen, current) {
		return errDeleteChanged
	}
	if seen.IsDir() {
		return s.withReleasedWatches(filepath.Join(s.Root(), rel), func() error { return dir.RemoveAll(name) })
	}
	return dir.Remove(name)
}

func openDeleteParent(root, rel string) (*os.Root, string, error) {
	abs, err := paths.ResolveEntry(root, rel)
	if err != nil {
		return nil, "", err
	}
	parent := filepath.Dir(abs)
	if err := assertContainedReal(root, parent); err != nil {
		return nil, "", err
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return nil, "", err
	}
	if parent == root {
		return base, filepath.Base(abs), nil
	}
	defer base.Close()
	subdir, err := filepath.Rel(root, parent)
	if err != nil {
		return nil, "", err
	}
	dir, err := base.OpenRoot(subdir)
	return dir, filepath.Base(abs), err
}
