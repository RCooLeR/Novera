package paths

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolvePreservesSignificantWhitespace(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{" leading.txt", "name\u00a0", "\u3000a/b\u3000"} {
		got, err := Resolve(root, name)
		if err != nil || got != filepath.Join(root, name) {
			t.Errorf("Resolve(%q) = %q, %v", name, got, err)
		}
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"file ", "folder./file", "dir /file", "a:b", "file:stream", "x/c:d", "bad\x01name", "nul.txt", "CON", "foo*"} {
			if _, err := ResolveEntry(root, name); !errors.Is(err, ErrEscapesWorkspace) {
				t.Errorf("ResolveEntry(%q) accepted an ambiguous name: %v", name, err)
			}
			if _, err := Resolve(root, name); !errors.Is(err, ErrEscapesWorkspace) {
				t.Errorf("Resolve(%q) accepted an ambiguous name: %v", name, err)
			}
		}
	}
}

func TestResolveRejectsNonLocalInput(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{filepath.Join(root, "target"), "../target", "dir/../../target"} {
		if _, err := Resolve(root, name); !errors.Is(err, ErrEscapesWorkspace) {
			t.Errorf("Resolve(%q) error = %v", name, err)
		}
	}
	for _, name := range []string{"", ".", "dir/.."} {
		if got, err := Resolve(root, name); err != nil || got != root {
			t.Errorf("Resolve(%q) = %q, %v", name, got, err)
		}
	}
}

func TestResolveEntryRejectsRootAndLinkedParents(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"", ".", "..", "sub/..", "../outside", "sub/."} {
		if _, err := ResolveEntry(root, name); !errors.Is(err, ErrEscapesWorkspace) {
			t.Errorf("ResolveEntry(%q) error = %v", name, err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := ResolveEntry(root, "link/new/file"); !errors.Is(err, ErrEscapesWorkspace) {
		t.Fatalf("linked parent error = %v", err)
	}
}
