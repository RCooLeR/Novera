package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRenameRejectsOccupiedDestination(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	for _, name := range []string{"source", "target"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	target := "target"
	if runtime.GOOS == "windows" {
		target = "TARGET"
	}
	if err := s.Rename("source", target); !errors.Is(err, os.ErrExist) {
		t.Fatalf("Rename error = %v, want os.ErrExist", err)
	}
	assertTransformFileContent(t, filepath.Join(root, "source"), "source")
	assertTransformFileContent(t, filepath.Join(root, "target"), "target")
	if err := s.Rename("source", "nested/moved"); err != nil {
		t.Fatal(err)
	}
	assertTransformFileContent(t, filepath.Join(root, "nested/moved"), "source")
}

func TestEntryMutationsPreserveSignificantWhitespace(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	for _, name := range []string{"file", " file", "file\u00a0"} {
		if _, err := s.CreateFile(name); err != nil {
			t.Fatal(err)
		}
		identity, err := CaptureApprovalResource(s, name)
		if err != nil || identity.Path != name {
			t.Fatalf("identity for %q = %q, %v", name, identity.Path, err)
		}
	}
	if err := s.Rename(" file", " renamed"); err != nil {
		t.Fatal(err)
	}
	review, err := s.PrepareDelete("file\u00a0", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("file\u00a0", review); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file", " renamed"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "file\u00a0")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("selected file remains: %v", err)
	}
}

func TestEntryMutationsActOnLinkItself(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "target/file")
	if err := os.Symlink("target", filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	s := openTransformTestWorkspace(t, root)
	if err := s.Rename("target/file", "link"); err == nil {
		t.Fatal("rename replaced an existing symlink")
	}
	if err := s.Rename("link", "moved"); err != nil {
		t.Fatal(err)
	}
	if dest, err := os.Readlink(filepath.Join(root, "moved")); err != nil || dest != "target" {
		t.Fatalf("renamed link = %q, %v", dest, err)
	}
	review, err := s.PrepareDelete("moved", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("moved", review); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "moved")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted link remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "target/file")); err != nil {
		t.Fatal(err)
	}
}
