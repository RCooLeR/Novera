//go:build windows

package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsSavePreservesAttributesAndNamedStreams(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	path := filepath.Join(root, "hidden.txt")
	if err := os.WriteFile(path, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	stream := path + ":metadata"
	if err := os.WriteFile(stream, []byte("original metadata"), 0o600); err != nil {
		t.Skipf("volume does not support named streams: %v", err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	const flags = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED
	if err := windows.SetFileAttributes(name, flags); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteFile("hidden.txt", "after", revisionOfFile(path), "utf-8"); err != nil {
		t.Fatal(err)
	}
	assertTransformFileContent(t, path, "after")
	assertTransformFileContent(t, stream, "original metadata")
	attributes, err := windows.GetFileAttributes(name)
	if err != nil || attributes&flags != flags {
		t.Fatalf("attributes = %x, %v", attributes, err)
	}
}

func TestWindowsSaveRefusesReadOnly(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	path := filepath.Join(root, "locked.txt")
	if err := os.WriteFile(path, []byte("before"), 0o400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0o600)
	if _, err := s.WriteFile("locked.txt", "after", revisionOfFile(path), "utf-8"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("read-only error = %v", err)
	}
	assertTransformFileContent(t, path, "before")
}
