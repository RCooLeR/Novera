package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSavePreservesExecutableAndRefusesHardLinks(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	path := filepath.Join(root, "script")
	if err := os.WriteFile(path, []byte("start"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteFile("script", "updated", revisionOfFile(path), "utf-8"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o750 {
		t.Fatalf("mode changed: %v", info.Mode())
	}
	if err := os.Link(path, filepath.Join(root, "alias")); err != nil {
		t.Skipf("no hard links: %v", err)
	}
	if _, err := s.WriteFile("script", "broken", revisionOfFile(path), "utf-8"); err == nil || !strings.Contains(err.Error(), "hard links") {
		t.Fatalf("unsafe replacement error = %v", err)
	}
	assertTransformFileContent(t, path, "updated")
}

func TestApprovalRevealsResolvedParentAndMissingName(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	if err := os.Mkdir(filepath.Join(root, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(root, "link")); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	for _, state := range []string{"missing", "file-sha256"} {
		identity, err := CaptureApprovalResource(s, "link/ notes")
		if err != nil || identity.Path != "link/ notes" || identity.LinkTarget != "real/ notes" || identity.State != state {
			t.Fatalf("approval = %+v, %v", identity, err)
		}
		if err := os.WriteFile(filepath.Join(root, "real", " notes"), []byte("one"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkspaceSwitchCancelsTrackedOperations(t *testing.T) {
	s := newSvc(t)
	w := s.beginTransform()
	next := t.TempDir()
	err := w.runTracked(t.Context(), "test", "transition", func(ctx context.Context) error {
		if _, err := s.Open(next); err != nil {
			return err
		}
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("switch error: %v", err)
	}
}

func TestWorkspaceOperationsFollowGeneration(t *testing.T) {
	s := newSvc(t)
	first, finishFirst, root, firstGeneration := s.beginOperation(t.Context())
	defer finishFirst()
	if _, err := s.Open(root); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(first.Err(), context.Canceled) {
		t.Fatal("reopening the same path left an old operation running")
	}
	second, finishSecond, _, secondGeneration := s.beginOperation(t.Context())
	defer finishSecond()
	finishFirst()
	if secondGeneration == firstGeneration || second.Err() != nil {
		t.Fatal("stale operation cleanup affected the reopened workspace")
	}
	s.Close()
	if !errors.Is(second.Err(), context.Canceled) {
		t.Fatal("closing the workspace left an operation running")
	}
}

func TestCancelledTableReadsLeaveNoCursor(t *testing.T) {
	s := newSvc(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.QueryTable(ctx, "data.csv", TableQuery{Offset: 4200, SortCol: -1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("query error = %v", err)
	}
	if _, err := s.TableInfo(ctx, "data.csv", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("index error = %v", err)
	}
	if s.browseCur != nil || s.tableIdx != nil {
		t.Fatal("published cancelled state")
	}
}
