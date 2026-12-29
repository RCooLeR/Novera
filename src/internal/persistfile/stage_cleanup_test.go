package persistfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStageCleanupKeepsSubstitutedEntry(t *testing.T) {
	dir := t.TempDir()
	f, err := CreateStage(dir, ".stage-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	cleanup := CleanupStage(f)
	defer cleanup()
	if err := KeepStage(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.Name(), []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if got, err := os.ReadFile(f.Name()); err != nil || string(got) != "user" {
		t.Fatalf("substituted entry %q, %v", got, err)
	}
}
