package gitsvc

import (
	"errors"
	"fmt"
)

// Stage adds a path to the index.
func (s *Service) Stage(rel string) (Status, error) { return s.fileAction(rel, "stage") }

// Unstage removes a path from the index (keeps working-tree changes).
func (s *Service) Unstage(rel string) (Status, error) { return s.fileAction(rel, "unstage") }

// StageAll leaves workspace metadata for explicit individual review.
// Both pathspecs are constants. User-supplied paths always use literal mode.
func (s *Service) StageAll() (Status, error) {
	root := s.root()
	if err := s.requireRepositoryRoot(root); err != nil {
		return Status{}, err
	}
	if err := s.checkIndexChange(root, ""); err != nil {
		return Status{}, err
	}
	if err := s.gitRunAt(root, mutationTimeout, "add", "-A", "--", ".", ":(top,exclude).novera"); err != nil {
		return Status{}, err
	}
	return s.statusAfterIndexChange(root), nil
}

func (s *Service) fileAction(rel, action string) (Status, error) {
	root := s.root()
	if err := s.requireRepositoryRoot(root); err != nil {
		return Status{}, err
	}
	clean, err := cleanRelPath(rel)
	if err != nil {
		return Status{}, err
	}
	if err := s.checkIndexChange(root, clean); err != nil {
		return Status{}, err
	}
	switch action {
	case "stage":
		err = s.gitRunAt(root, mutationTimeout, "--literal-pathspecs", "add", "--", clean)
	case "unstage":
		err = s.unstageAt(root, clean)
	default:
		return Status{}, fmt.Errorf("unsupported action %q", action)
	}
	if err != nil {
		return Status{}, err
	}
	return s.statusAfterIndexChange(root), nil
}

// The index write already succeeded. A failed follow-up read invalidates
// the snapshot and must not suggest repeating the mutation.
func (s *Service) statusAfterIndexChange(root gitWorkspace) Status {
	status, err := s.statusAt(root)
	if err != nil {
		return Status{Message: "Git index updated. Could not refresh status: " + err.Error()}
	}
	return status
}

func (s *Service) checkIndexChange(root gitWorkspace, path string) error {
	// Use Git's literal path matching for directories too. Adding a directory
	// would otherwise resolve all conflicts below it without a review.
	args := []string{"ls-files", "--unmerged", "-z", "--"}
	if path != "" {
		args = append(args, path)
	}
	unmerged, err := s.gitAt(root, statusTimeout, args...)
	if err != nil {
		return fmt.Errorf("check for Git conflicts: %w", err)
	}
	if unmerged != "" {
		return errors.New("Resolve Git conflicts in Terminal before changing these staged files.")
	}
	hooked, err := s.hasHooks(root, "post-index-change")
	if err != nil {
		return err
	}
	if hooked {
		return errors.New("This repository uses Git index hooks. Stage or unstage in Terminal to run them.")
	}
	return nil
}

func (s *Service) unstageAt(root gitWorkspace, path string) error {
	snapshot, err := s.readRepositorySnapshot(root)
	if err != nil {
		return err
	}
	if snapshot.head == "" {
		// There is no HEAD to restore from. Keep the working file and refuse
		// to discard an index-only version if it has diverged.
		return s.gitRunAt(root, mutationTimeout, "--literal-pathspecs", "rm", "--cached", "--", path)
	}
	args := []string{"--literal-pathspecs", "restore", "--staged", "--", path}
	for _, change := range snapshot.changes {
		if change.Path == path && change.Index == "R" {
			before, err := cleanRelPath(change.OldPath)
			if err != nil {
				return err
			}
			args = append(args, before)
			break
		}
	}
	return s.gitRunAt(root, mutationTimeout, args...)
}
