package gitsvc

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const reviewedCommitChanged = "The branch or staged content changed. Review Source Control before committing."

// Commit publishes only the immutable tree matching the reviewed snapshot. A
// later index rewrite cannot change which files or bytes make it into the commit.
func (s *Service) Commit(subject, body, reviewed string) (CommitResult, error) {
	subject, body = strings.TrimSpace(subject), strings.TrimSpace(body)
	if subject == "" {
		return CommitResult{Message: "A commit message is required."}, nil
	}
	root := s.root()
	if err := s.requireRepositoryRoot(root); err != nil {
		return CommitResult{}, err
	}
	snapshot, err := s.readRepositorySnapshot(root)
	if err != nil {
		return CommitResult{}, err
	}
	if snapshot.branch == "(detached)" || snapshot.conflicted {
		return CommitResult{Message: "Resolve the Git state or commit in Terminal."}, nil
	}
	if reviewed == "" || len(snapshot.staged) == 0 || reviewed != reviewToken(root, snapshot.branch, snapshot.head, snapshot.staged) {
		return CommitResult{Message: reviewedCommitChanged}, nil
	}
	if reason, err := s.commitPolicy(root); err != nil || reason != "" {
		return CommitResult{Message: reason}, err
	}

	tree, err := s.gitAt(root, mutationTimeout, "write-tree")
	if err != nil {
		return CommitResult{}, fmt.Errorf("capture staged tree: %w", err)
	}
	tree = strings.TrimSpace(tree)
	if !isObjectID(tree) {
		return CommitResult{}, errors.New("Git did not return a staged tree")
	}
	base := snapshot.head
	if base == "" {
		// mktree reads EOF and records the empty tree in this repository's object format.
		base, err = s.gitAt(root, statusTimeout, "mktree")
		if err != nil {
			return CommitResult{}, fmt.Errorf("read empty tree: %w", err)
		}
		base = strings.TrimSpace(base)
	}
	if !isObjectID(base) {
		return CommitResult{}, errors.New("Git did not return a valid base revision")
	}
	entries, err := s.readTreeChanges(root, base, tree)
	if err != nil {
		return CommitResult{}, err
	}
	if reviewed != reviewToken(root, snapshot.branch, snapshot.head, entries) {
		return CommitResult{Message: reviewedCommitChanged}, nil
	}
	args := []string{"commit-tree", tree, "-m", subject}
	if snapshot.head != "" {
		args = append(args, "-p", snapshot.head)
	}
	if body != "" {
		args = append(args, "-m", body)
	}
	commit, err := s.gitAt(root, mutationTimeout, args...)
	if err != nil {
		return CommitResult{}, fmt.Errorf("create reviewed commit: %w", err)
	}
	commit = strings.TrimSpace(commit)
	if !isObjectID(commit) {
		return CommitResult{}, errors.New("Git did not return a commit revision")
	}

	// Check once more before publishing. The explicitly named branch and expected
	// old object protect the ref update even if another process changes HEAD.
	latest, err := s.readRepositorySnapshot(root)
	if err != nil {
		return CommitResult{}, err
	}
	if latest.conflicted || reviewed != reviewToken(root, latest.branch, latest.head, latest.staged) {
		return CommitResult{Message: reviewedCommitChanged}, nil
	}
	if reason, err := s.commitPolicy(root); err != nil || reason != "" {
		return CommitResult{Message: reason}, err
	}
	previous := snapshot.head
	if previous == "" {
		previous = strings.Repeat("0", len(commit))
	}
	if err := s.gitRunAt(root, mutationTimeout, "update-ref", "-m", "commit: "+subject, "refs/heads/"+snapshot.branch, commit, previous); err != nil {
		return CommitResult{}, fmt.Errorf("publish reviewed commit: %w", err)
	}
	result := CommitResult{Hash: commit, ShortHash: commit[:8], Committed: true, Subject: subject, Message: "Committed."}
	result.Status, err = s.statusAt(root)
	if err != nil {
		result.RefreshError = fmt.Sprintf("refresh status: %v", err)
		result.Message = "Commit succeeded, but repository status could not be refreshed."
	}
	return result, nil
}

func isObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s *Service) readTreeChanges(root gitWorkspace, base, tree string) ([]stagedEntry, error) {
	raw, err := s.gitAt(root, diffTimeout, "diff-tree", "-r", "--no-commit-id", "--raw", "--no-abbrev", "--no-renames", "-z", base, tree)
	if err != nil {
		return nil, fmt.Errorf("verify staged tree: %w", err)
	}
	var entries []stagedEntry
	for raw != "" {
		metadata, rest, ok := strings.Cut(raw, "\x00")
		if !ok || !strings.HasPrefix(metadata, ":") {
			return nil, errors.New("invalid staged tree diff record")
		}
		fields := strings.Fields(metadata)
		path, next, ok := strings.Cut(rest, "\x00")
		if !ok || path == "" || len(fields) != 5 || len(entries) >= maxStatusChanges {
			return nil, errors.New("invalid staged tree diff record")
		}
		entries = append(entries, stagedEntry{path, fields[1], fields[3]})
		raw = next
	}
	return entries, nil
}

func (s *Service) optionalGitConfig(root gitWorkspace, valueType, key string) (string, error) {
	value, err := s.gitAt(root, statusTimeout, "config", valueType, "--get", key)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return "", nil
	}
	return strings.TrimSuffix(value, "\n"), err
}

// Reviewed commits use plumbing to fix the tree before publishing it. Defer to
// ordinary Git whenever repository policy needs a hook or a signing prompt.
func (s *Service) commitPolicy(root gitWorkspace) (string, error) {
	signing, err := s.optionalGitConfig(root, "--bool", "commit.gpgSign")
	if err != nil {
		return "", fmt.Errorf("check Git signing policy: %w", err)
	}
	if signing == "true" {
		return "This repository requires commit signing. Commit in Terminal to use its signing policy.", nil
	}
	dir, err := s.gitAt(root, statusTimeout, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return "", err
	}
	dir = strings.TrimSuffix(dir, "\n")
	for _, state := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "SQUASH_MSG", "rebase-apply", "rebase-merge", "sequencer"} {
		if _, err := os.Stat(filepath.Join(dir, state)); err == nil {
			return "A Git operation is in progress. Complete it in Terminal to preserve its history.", nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	hooks, err := s.optionalGitConfig(root, "--path", "core.hooksPath")
	if err != nil {
		return "", fmt.Errorf("check Git hook policy: %w", err)
	}
	if hooks == "" {
		commonDir, err := s.gitAt(root, statusTimeout, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return "", err
		}
		hooks = filepath.Join(strings.TrimSuffix(commonDir, "\n"), "hooks")
	} else if !filepath.IsAbs(hooks) {
		hooks = filepath.Join(root.path, hooks)
	}
	for _, hook := range []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "reference-transaction"} {
		if _, err := os.Stat(filepath.Join(hooks, hook)); err == nil {
			return "This repository uses Git commit hooks. Commit in Terminal to run them.", nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", nil
}
