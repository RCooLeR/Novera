package gitsvc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompletedIndexChangeReportsRefreshFailureSeparately(t *testing.T) {
	svc := testGitService(t)
	t.Setenv("NOVERA_GIT_STATUS_MODE", "fail")
	status := svc.statusAfterIndexChange(svc.root())
	if status.Available || !strings.Contains(status.Message, "index updated") || !strings.Contains(status.Message, "read git status") {
		t.Fatalf("unexpected post-mutation status: %+v", status)
	}
}

func TestStageUsesLiteralNamesOnUnbornBranch(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	for _, name := range []string{"[ab].txt", "a.txt", "-dash.txt"} {
		writeReviewedFixture(t, svc, name, "preserve me")
	}
	for _, name := range []string{"[ab].txt", "-dash.txt"} {
		if _, err := svc.Stage(name); err != nil {
			t.Fatal(err)
		}
		if got := git("ls-files", "-z"); got != name+"\x00" {
			t.Fatalf("unexpected staged paths %q", got)
		}
		if _, err := svc.Unstage(name); err != nil {
			t.Fatal(err)
		}
		if got := git("ls-files", "-z"); got != "" {
			t.Fatalf("unborn branch still has staged paths %q", got)
		}
		data, err := os.ReadFile(filepath.Join(svc.ws.Root(), name))
		if err != nil || string(data) != "preserve me" {
			t.Fatal("unstage changed the working file")
		}
	}
}

func TestUnstageBothSidesOfRename(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	writeReviewedFixture(t, svc, "old.txt", "preserve me")
	git("add", "old.txt")
	git("commit", "-m", "initial")
	git("mv", "old.txt", "new.txt")
	if _, err := svc.Unstage("new.txt"); err != nil {
		t.Fatal(err)
	}
	if got := git("diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("unstaging a rename left a staged deletion: %q", got)
	}
	if data, err := os.ReadFile(filepath.Join(svc.ws.Root(), "new.txt")); err != nil || string(data) != "preserve me" {
		t.Fatal("unstage changed the working file")
	}
}

func TestStageAllExcludesMetadataInOlderWorkspaces(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	if err := os.Mkdir(filepath.Join(svc.ws.Root(), ".novera"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeReviewedFixture(t, svc, ".novera/artifacts.json", "{}")
	writeReviewedFixture(t, svc, "report.txt", "result")
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")
	if _, err := svc.StageAll(); err != nil {
		t.Fatal(err)
	}
	if got := git("ls-files", "-z"); got != "report.txt\x00" {
		t.Fatalf("unexpected staged paths %q", got)
	}
}
