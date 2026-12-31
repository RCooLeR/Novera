package bigfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"novera/internal/workspace"
)

func TestWorkspaceFileOpenContainsRendererPathsAndRetainsDialogConsent(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(outsideDir, "outside.txt")
	inside := filepath.Join(root, "inside.txt")
	for _, path := range []string{inside, outside} {
		if err := os.WriteFile(path, []byte("synthetic\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws := workspace.New()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ws.Close)
	s := NewWorkspaceFileService(ws)
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	for _, path := range []string{inside, "inside.txt"} {
		meta, err := s.OpenFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.CloseFile(meta.FileID); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{outside, "../outside.txt"} {
		if _, err := s.OpenFile(path); err == nil {
			t.Fatal("renderer opened an external path without native consent")
		}
	}
	// The native-dialog helper is the sole external-open admission point.
	meta, err := s.openDialogFile(outside, s.reg.RendererEpoch())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CloseFile(meta.FileID); err != nil {
		t.Fatal(err)
	}
	ws.Close()
	meta, err = s.OpenFile(outside)
	if err != nil {
		t.Fatal("explicitly selected file could not reopen after tab close:", err)
	}
	if err := s.CloseFile(meta.FileID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenFile(inside); err == nil {
		t.Fatal("closed workspace still admitted a renderer path")
	}
}

func TestWorkspaceFileOpenRejectsLinkedFilesAndParents(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	outside := filepath.Join(other, "outside.txt")
	if err := os.WriteFile(outside, []byte("synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked.txt")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := os.Symlink(other, filepath.Join(root, "linked-dir")); err != nil {
		t.Fatal(err)
	}
	ws := workspace.New()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ws.Close)
	s := NewWorkspaceFileService(ws)
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	for _, rel := range []string{"linked.txt", "linked-dir/outside.txt"} {
		if _, err := s.OpenFile(filepath.Join(root, rel)); err == nil {
			t.Fatalf("followed untrusted link %q", rel)
		}
	}
}

func TestWorkspaceFileOpenRejectsGenerationChangeAfterAcquisition(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.txt")
	if err := os.WriteFile(path, []byte("synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	checks := 0
	meta, err := s.openFile(path, s.reg.RendererEpoch(), func() error {
		checks++
		if checks == 2 {
			return workspace.ErrWorkspaceChanged
		}
		return nil
	})
	if !errors.Is(err, workspace.ErrWorkspaceChanged) || meta.FileID != "" {
		t.Fatalf("stale acquisition returned metadata: %+v %v", meta, err)
	}
}
