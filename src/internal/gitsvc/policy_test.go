package gitsvc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertNoGitMarker(t *testing.T, svc *Service) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(svc.ws.Root(), "ran-marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Git ran a configured program: %v", err)
	}
}

func TestStageRefusesExternalConversionsWithoutRunningThem(t *testing.T) {
	for _, kind := range []string{"clean", "process"} {
		t.Run(kind, func(t *testing.T) {
			svc, git := reviewedGitFixture(t)
			writeReviewedFixture(t, svc, ".gitattributes", "*.txt filter=Demo.Test\n")
			writeReviewedFixture(t, svc, "file.txt", "never stage these raw bytes\n")
			writeReviewedFixture(t, svc, "ordinary", "unchanged\n")
			git("config", "filter.Demo.Test."+kind, "echo called >ran-marker; exit 1")
			if _, err := svc.Stage("ordinary"); err != nil {
				t.Fatal(err)
			}
			before := git("ls-files", "-s", "-z")
			for _, stage := range []func() (Status, error){
				func() (Status, error) { return svc.Stage("file.txt") },
				svc.StageAll,
			} {
				_, err := stage()
				assertNoGitMarker(t, svc)
				if err == nil || !strings.Contains(err.Error(), "Terminal") {
					t.Fatalf("expected filter guidance, got %v", err)
				}
				if git("ls-files", "-s", "-z") != before {
					t.Fatal("failed conversion changed the index")
				}
			}
		})
	}
}

func TestIndexChangesDisableFSMonitor(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "file.txt", "data\n")
	git("config", "core.fsmonitor", "echo called >ran-marker; exit 1")
	if _, err := svc.Stage("file.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Unstage("file.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StageAll(); err != nil {
		t.Fatal(err)
	}
	assertNoGitMarker(t, svc)
}

func TestIndexHookRequiresTerminal(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "file.txt", "data\n")
	git("add", "file.txt")
	token := reviewFixture(t, svc)
	before := git("ls-files", "-s", "-z")
	if err := os.Mkdir(filepath.Join(svc.ws.Root(), ".git", "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(svc.ws.Root(), ".git", "hooks", "post-index-change")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho called >ran-marker\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, action := range []func() (Status, error){
		svc.StageAll,
		func() (Status, error) { return svc.Stage("file.txt") },
		func() (Status, error) { return svc.Unstage("file.txt") },
	} {
		if _, err := action(); err == nil || !strings.Contains(err.Error(), "index hooks") {
			t.Fatalf("expected index hook guidance, got %v", err)
		}
	}
	result, err := svc.Commit("Hooked", "", token)
	if err != nil || result.Committed || !strings.Contains(result.Message, "commit hooks") {
		t.Fatalf("index hook policy = %+v, %v", result, err)
	}
	if git("ls-files", "-s", "-z") != before {
		t.Fatal("refusing a hook changed the index")
	}
	assertNoGitMarker(t, svc)
}

func TestConfiguredIndexHookRespectsDisabledHooksDirectory(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	git("config", "core.hooksPath", "/dev/null")
	writeReviewedFixture(t, svc, "file.txt", "data\n")
	if _, err := svc.StageAll(); err != nil {
		t.Fatal(err)
	}
	git("config", "hook.check.event", "post-index-change")
	git("config", "hook.check.command", "echo called >ran-marker")
	if _, err := svc.Unstage("file.txt"); err == nil || !strings.Contains(err.Error(), "index hooks") {
		t.Fatalf("expected configured hook guidance, got %v", err)
	}
	assertNoGitMarker(t, svc)
}

func TestCommitDefersConfiguredAndExecutableHooks(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "file.txt", "data\n")
	git("add", "file.txt")
	token := reviewFixture(t, svc)
	git("config", "hook.check.event", "pre-commit")
	git("config", "--add", "hook.check.event", "post-merge")
	git("config", "hook.check.command", "echo called >ran-marker")
	check := func() {
		t.Helper()
		result, err := svc.Commit("Hooked", "", token)
		if err != nil || result.Committed || !strings.Contains(result.Message, "commit hooks") {
			t.Fatalf("hook policy = %+v, %v", result, err)
		}
		assertNoGitMarker(t, svc)
	}
	check()
	git("config", "--remove-section", "hook.check")
	if err := os.Mkdir(filepath.Join(svc.ws.Root(), ".git", "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeReviewedFixture(t, svc, ".git/hooks/pre-commit.exe", "")
	check()
}
