package watcher

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSelfWriteDetectsImmediateFormatterRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "note")
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte("aaa")))
	for _, data := range []string{"aaa", "bbb"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if changed, removed := changedAfterSave(path, expected); changed != (data == "bbb") || removed {
			t.Fatalf("data %q changed %v removed %v", data, changed, removed)
		}
	}
}

func TestReleaseWatchesDropsOnlySelectedTree(t *testing.T) {
	root := t.TempDir()
	backend := newFakeWatchBackend()
	s := serviceWithFake(root, backend, newErrorSink())
	defer s.ServiceShutdown()
	if err := s.Watch([]string{"src/sub/file", "source/file"}); err != nil {
		t.Fatal(err)
	}
	release := ReleaseWatches(s, filepath.Join(root, "src"))
	release()
	added, _, _ := backend.snapshot()
	if added[filepath.Join(root, "src", "sub")] || !added[filepath.Join(root, "source")] {
		t.Fatalf("remaining watches: %v", added)
	}
}
