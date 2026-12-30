// Package gitsvc is the Wails service backing the Source Control panel. It
// shells out to the system `git` (like a real IDE) but with hardened,
// non-interactive env and correct porcelain parsing (-z + core.quotepath=false)
// so filenames with spaces/non-ASCII are handled — a bug in the prior
// generation. Diffs are returned as old/new content so the frontend can render
// them with Monaco's diff editor (no fragile patch parsing).
package gitsvc

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"novera/internal/paths"
	"novera/internal/workspace"
)

const (
	statusTimeout    = 5 * time.Second
	snapshotTimeout  = 30 * time.Second
	diffTimeout      = 8 * time.Second
	mutationTimeout  = 5 * time.Minute
	gitWaitDelay     = 2 * time.Second
	maxDiffBytes     = 2 << 20 // 2 MiB per side before we mark the diff too large
	maxGitOutput     = 4 << 20 // hard acquisition cap for structured git stdout
	maxGitStderr     = 64 << 10
	maxStatusChanges = 50_000
)

var errGitOutputTooLarge = errors.New("git output exceeds safety limit")

type gitWorkspace struct {
	path       string
	generation uint64
	err        error
}

// Service is the bound Wails git service.
type Service struct {
	ws      *workspace.Service
	command func(context.Context, string, ...string) *exec.Cmd
}

// New constructs the Git service with the active workspace's trust gate.
func New(ws *workspace.Service) *Service { return &Service{ws: ws} }

// FileChange is one entry in the status lists.
type FileChange struct {
	Path     string `json:"path"`
	OldPath  string `json:"oldPath"`
	Index    string `json:"index"`    // staged status code
	Worktree string `json:"worktree"` // working-tree status code
	Summary  string `json:"summary"`  // modified|added|deleted|untracked|renamed|changed
	Staged   bool   `json:"staged"`
}

// Status is the repository snapshot rendered by the Source Control panel.
type Status struct {
	Available   bool         `json:"available"` // a repo is present and readable
	Branch      string       `json:"branch"`
	Head        string       `json:"head"`
	AheadBehind string       `json:"aheadBehind"`
	Staged      []FileChange `json:"staged"`
	Unstaged    []FileChange `json:"unstaged"`
	Message     string       `json:"message"`
	ReviewToken string       `json:"reviewToken"` // binds a commit to the staged objects shown in this snapshot
}

// DiffContent carries both sides so Monaco's diff editor renders the change.
type DiffContent struct {
	Path    string `json:"path"`
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
	Binary  bool   `json:"binary"`
	Message string `json:"message"`
}

// CommitResult reports the outcome of a commit and the refreshed status.
type CommitResult struct {
	Hash         string `json:"hash"`
	ShortHash    string `json:"shortHash"`
	Subject      string `json:"subject"`
	Message      string `json:"message"`
	Status       Status `json:"status"`
	Committed    bool   `json:"committed"`
	RefreshError string `json:"refreshError"`
}

var (
	errRepositorySubfolder = errors.New("open the Git repository root to use source control")
	errNotWorktree         = errors.New("this folder is not a Git worktree")
)

// Source Control works with the repository index as a whole. A workspace
// opened below the root must not operate on that shared index or show sibling files.
func (s *Service) requireRepositoryRoot(root gitWorkspace) error {
	output, err := s.gitAt(root, statusTimeout, "rev-parse", "--is-inside-work-tree", "--show-prefix")
	if err != nil {
		return err
	}
	inside, prefix, _ := strings.Cut(output, "\n")
	if strings.TrimSpace(inside) != "true" {
		return errNotWorktree
	}
	if prefix != "\n" && prefix != "\r\n" && prefix != "" {
		return errRepositorySubfolder
	}
	return nil
}

// Status returns the working-tree status, or Available=false with a message
// when there is no workspace / not a git repo.
func (s *Service) Status() (Status, error) {
	return s.statusAt(s.root())
}

func (s *Service) statusAt(root gitWorkspace) (Status, error) {
	if errors.Is(root.err, paths.ErrNoWorkspace) {
		return Status{Message: "Open a folder to use source control."}, nil
	}
	if root.err != nil {
		// Status is polled in the background, including in restricted folders.
		return Status{Message: root.err.Error()}, nil
	}
	if err := s.requireRepositoryRoot(root); err != nil {
		if errors.Is(err, errRepositorySubfolder) {
			return Status{Message: "Open the Git repository root to use source control."}, nil
		}
		if errors.Is(err, errNotWorktree) {
			return Status{Message: "This folder is not a Git worktree."}, nil
		}
		if errors.Is(err, exec.ErrNotFound) {
			return Status{Message: "Git is unavailable. Install Git and restart Novera."}, nil
		}
		if isExpectedRepoUnavailable(err) {
			return Status{Message: repoUnavailableMessage(err)}, nil
		}
		return Status{}, fmt.Errorf("probe git repository: %w", err)
	}
	snapshot, err := s.readRepositorySnapshot(root)
	if err != nil {
		return Status{}, err
	}
	branch := snapshot.branch
	if branch == "(detached)" {
		branch = "detached"
	}
	head := snapshot.head
	if len(head) > 8 {
		head = head[:8]
	}
	token := ""
	if snapshot.branch != "(detached)" && !snapshot.conflicted && len(snapshot.staged) > 0 {
		token = reviewToken(root, snapshot.branch, snapshot.head, snapshot.staged)
	}
	staged, unstaged := splitChanges(snapshot.changes)
	msg := fmt.Sprintf("%s is clean.", branch)
	if len(snapshot.changes) > 0 {
		msg = fmt.Sprintf("%s · %d changed file(s)", branch, len(snapshot.changes))
	}
	return Status{
		Available:   true,
		Branch:      branch,
		Head:        head,
		AheadBehind: snapshot.aheadBehind,
		Staged:      staged,
		Unstaged:    unstaged,
		Message:     msg,
		ReviewToken: token,
	}, nil
}

func (s *Service) readRepositorySnapshot(root gitWorkspace) (repositorySnapshot, error) {
	raw, err := s.gitAt(root, snapshotTimeout, "status", "--porcelain=v2", "-z", "--branch")
	if err != nil {
		return repositorySnapshot{}, fmt.Errorf("read git status: %w", err)
	}
	snapshot, err := parseStatusZ(raw)
	if err != nil {
		return repositorySnapshot{}, fmt.Errorf("parse git status: %w", err)
	}
	return snapshot, nil
}
