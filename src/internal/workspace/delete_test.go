package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDeleteRefusesFileReplacedByFolder(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	writeFixture(t, root, "item")
	if _, err := s.PrepareDelete("item", true); !errors.Is(err, errDeleteChanged) {
		t.Fatalf("stale tree kind accepted: %v", err)
	}
	token, err := s.PrepareDelete("item", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("item", "original"); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "item/keep.txt")
	if err := s.Delete("item", token); !errors.Is(err, errDeleteChanged) {
		t.Fatalf("accepted a different kind of entry: %v", err)
	}
	assertTransformFileContent(t, filepath.Join(root, "item", "keep.txt"), "package x\n// TODO: do it\n")
}

func TestDeleteRejectsSameMetadataReplacement(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	stamp := time.Unix(1700000000, 0)
	for _, name := range []string{"selected", "replacement"} {
		writeFixture(t, root, name)
		if err := os.Chtimes(filepath.Join(root, name), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	token, err := s.PrepareDelete("selected", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("selected", "original"); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("replacement", "selected"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("selected", token); !errors.Is(err, errDeleteChanged) {
		t.Fatalf("replacement accepted: %v", err)
	}
	assertTransformFileContent(t, filepath.Join(root, "selected"), "package x\n// TODO: do it\n")
}

func TestDeleteReviewBelongsToOneFolderAndWorkspaceIncarnation(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	writeFixture(t, root, "sub/folder/child")
	const rel = "sub/folder"
	prepare := func() string {
		token, err := s.PrepareDelete(rel, true)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	expired := prepare()
	s.deleteReview.expires = time.Now().Add(-time.Minute)
	if err := s.Delete(rel, expired); !errors.Is(err, errDeleteChanged) {
		t.Fatalf("expired review accepted: %v", err)
	}
	previous := prepare()
	if _, err := s.Open(root); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(rel, previous); !errors.Is(err, errDeleteChanged) {
		t.Fatalf("old workspace confirmation accepted: %v", err)
	}
	token := prepare()
	if err := s.Delete("sub", token); !errors.Is(err, errDeleteChanged) {
		t.Fatalf("changed path accepted: %v", err)
	}
	if err := s.Delete(rel, token); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, rel)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reviewed folder still exists: %v", err)
	}
	if err := s.Delete(rel, token); !errors.Is(err, errDeleteChanged) {
		t.Fatalf("review replay accepted: %v", err)
	}
}
