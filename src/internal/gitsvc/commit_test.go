package gitsvc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"novera/internal/workspace"
)

func reviewedGitFixture(t *testing.T) (*Service, func(...string) string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is unavailable")
	}
	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		command := exec.Command(git, args...)
		command.Dir = root
		command.Env = append(nonInteractiveEnv(os.Environ()), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		data, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture Git %v: %v: %s", args, err, data)
		}
		return string(data)
	}
	run("init", "-b", "main", "--template=")
	run("config", "user.name", "Novera Test")
	run("config", "user.email", "novera-test@example.invalid")
	run("config", "core.hooksPath", ".git/hooks")
	run("config", "core.autocrlf", "false")
	run("config", "commit.gpgSign", "false")
	ws := workspace.New()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	trustGitWorkspace(t, ws)
	return New(ws), run
}

func writeReviewedFixture(t *testing.T, svc *Service, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(svc.ws.Root(), name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func reviewFixture(t *testing.T, svc *Service) string {
	t.Helper()
	status, err := svc.Status()
	if err != nil || status.ReviewToken == "" {
		t.Fatalf("staged status = %+v, %v", status, err)
	}
	return status.ReviewToken
}

func TestReviewedCommitRejectsSamePathBlobChanges(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "notes.txt", "base\n")
	git("add", "notes.txt")
	git("commit", "-m", "Initial")
	parent := git("rev-parse", "HEAD")
	writeReviewedFixture(t, svc, "notes.txt", "reviewed\n")
	git("add", "notes.txt")
	reviewed := reviewFixture(t, svc)
	writeReviewedFixture(t, svc, "notes.txt", "different bytes\n")
	git("add", "notes.txt")
	fresh := reviewFixture(t, svc)
	if fresh == reviewed {
		t.Fatal("restaging the same path did not change its review token")
	}
	result, err := svc.Commit("Draft subject", "The body", reviewed)
	if err != nil || result.Committed || result.Message != reviewedCommitChanged || git("rev-parse", "HEAD") != parent {
		t.Fatalf("stale commit = %+v, %v", result, err)
	}
	result, err = svc.Commit("Draft subject", "The body", fresh)
	if err != nil || !result.Committed || git("show", "HEAD:notes.txt") != "different bytes\n" {
		t.Fatalf("reviewed commit = %+v, %v", result, err)
	}
	if got := git("log", "-1", "--format=%B"); got != "Draft subject\n\nThe body\n\n" {
		t.Fatalf("commit message = %q", got)
	}
}

func TestReviewedCommitRejectsAnIndexChangeDuringTreeCapture(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "notes.txt", "reviewed\n")
	git("add", "notes.txt")
	reviewed := reviewFixture(t, svc)
	writeReviewedFixture(t, svc, "notes.txt", "late change\n")
	svc.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if firstSubcommand(args) == "write-tree" {
			git("add", "notes.txt")
		}
		return exec.CommandContext(ctx, name, args...)
	}
	result, err := svc.Commit("Review", "", reviewed)
	if err != nil || result.Committed || result.Message != reviewedCommitChanged {
		t.Fatalf("commit with concurrent index change = %+v, %v", result, err)
	}
	if git("show", ":notes.txt") != "late change\n" {
		t.Fatal("external index change was not preserved")
	}
}

func TestReviewedCommitRespectsHooksAndSigningPolicy(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "notes.txt", "reviewed\n")
	git("add", "notes.txt")
	reviewed := reviewFixture(t, svc)
	git("config", "commit.gpgSign", "true")
	result, err := svc.Commit("Signed", "", reviewed)
	if err != nil || result.Committed || !strings.Contains(result.Message, "requires commit signing") {
		t.Fatalf("signed policy = %+v, %v", result, err)
	}
	git("config", "commit.gpgSign", "false")
	if err := os.Mkdir(filepath.Join(svc.ws.Root(), ".git", "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeReviewedFixture(t, svc, ".git/hooks/pre-commit", "#!/bin/sh\nexit 1\n")
	result, err = svc.Commit("Hooked", "", reviewed)
	if err != nil || result.Committed || !strings.Contains(result.Message, "commit hooks") {
		t.Fatalf("hook policy = %+v, %v", result, err)
	}
}

func TestReviewedCommitPreservesConfirmedSuccessWhenRefreshFails(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "notes.txt", "first commit\n")
	git("add", "notes.txt")
	reviewed := reviewFixture(t, svc)
	t.Setenv("NOVERA_GIT_STATUS_MODE", "fail")
	updated := false
	svc.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		switch firstSubcommand(args) {
		case "update-ref":
			updated = true
		case "status":
			if updated {
				return helperGitCommand(ctx, name, args...)
			}
		}
		return exec.CommandContext(ctx, name, args...)
	}
	result, err := svc.Commit("Initial", "", reviewed)
	if err != nil || !result.Committed || result.RefreshError == "" || result.Hash+"\n" != git("rev-parse", "HEAD") {
		t.Fatalf("commit with failed refresh = %+v, %v", result, err)
	}
}

func TestDiffRejectsLossyText(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "notes.txt", "before \xe9\n")
	git("add", "notes.txt")
	git("commit", "-m", "Initial text")
	writeReviewedFixture(t, svc, "notes.txt", "before \xe8\n")
	for _, staged := range []bool{false, true} {
		if staged {
			git("add", "notes.txt")
		}
		diff, err := svc.Diff("notes.txt", "", staged)
		if err != nil || diff.Message != nonUTF8Diff || diff.OldText != "" || diff.NewText != "" {
			t.Fatalf("lossy diff (staged %v) = %+v, %v", staged, diff, err)
		}
		if _, err := FileDiff(svc, "notes.txt"); err == nil || !strings.Contains(err.Error(), "non-UTF-8") {
			t.Fatalf("lossy unified diff (staged %v) = %v", staged, err)
		}
	}
}

func TestStagedDeletionAndRecreatedFileHaveDistinctDiffs(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "notes.txt", "before\n")
	git("add", "notes.txt")
	git("commit", "-m", "Initial")
	git("rm", "notes.txt")
	writeReviewedFixture(t, svc, "notes.txt", "recreated\n")
	staged, err := svc.Diff("notes.txt", "", true)
	if err != nil || staged.Message != "" || staged.OldText != "before\n" || staged.NewText != "" {
		t.Fatalf("staged diff = %+v, %v", staged, err)
	}
	unstaged, err := svc.Diff("notes.txt", "", false)
	if err != nil || unstaged.Message != "" || unstaged.OldText != "" || unstaged.NewText != "recreated\n" {
		t.Fatalf("unstaged diff = %+v, %v", unstaged, err)
	}
}

func TestUnmergedIndexGetsAConflictRowAndDiffMessage(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "notes.txt", "base\n")
	git("add", "notes.txt")
	git("commit", "-m", "Initial")
	object := strings.TrimSpace(git("rev-parse", "HEAD:notes.txt"))
	command := exec.Command("git", "update-index", "--index-info")
	command.Dir = svc.ws.Root()
	command.Env = nonInteractiveEnv(os.Environ())
	command.Stdin = strings.NewReader("0 " + strings.Repeat("0", len(object)) + "\tnotes.txt\n" +
		"100644 " + object + " 2\tnotes.txt\n100644 " + object + " 3\tnotes.txt\n")
	if data, err := command.CombinedOutput(); err != nil {
		t.Fatalf("prepare test conflict: %v: %s", err, data)
	}
	status, err := svc.Status()
	if err != nil || status.ReviewToken != "" || len(status.Unstaged) != 1 || status.Unstaged[0].Summary != "conflicted" {
		t.Fatalf("conflicted status = %+v, %v", status, err)
	}
	diff, err := svc.Diff("notes.txt", "", false)
	if err != nil || !strings.Contains(diff.Message, "unmerged") {
		t.Fatalf("conflicted diff = %+v, %v", diff, err)
	}
	before := git("ls-files", "-u", "-z")
	writeReviewedFixture(t, svc, "other.txt", "unrelated\n")
	for _, action := range []func() (Status, error){
		svc.StageAll,
		func() (Status, error) { return svc.Stage("notes.txt") },
		func() (Status, error) { return svc.Unstage("notes.txt") },
	} {
		if _, err := action(); err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("expected conflict guidance, got %v", err)
		}
		if git("ls-files", "-u", "-z") != before || git("ls-files", "--", "other.txt") != "" {
			t.Fatal("refused action changed the index")
		}
	}
	if _, err := svc.Stage("other.txt"); err != nil || git("ls-files", "-u", "-z") != before {
		t.Fatalf("staging an unrelated path: %v", err)
	}
}
