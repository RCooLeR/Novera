package document

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"novera/internal/bigfile/settings"
	"novera/internal/persistfile"
)

func TestManagedIndexIgnoresLegacyRecoveryArtifacts(t *testing.T) {
	t.Setenv(settings.ConfigDirEnv, t.TempDir())
	doc := openDocumentBytes(t, []byte("first\nsecond\n"))
	path := indexCachePath(doc.Path())
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	backup := path + ".quarry.overwrite.bak"
	if err := os.WriteFile(backup, []byte("evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := doc.StartIndexing(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cache was blocked: %v", err)
	}
	if data, err := os.ReadFile(backup); err != nil || string(data) != "evidence" {
		t.Fatalf("changed legacy artifact: %v", err)
	}
}

func TestClearIndexCacheRecognizesOnlyOwnedFiles(t *testing.T) {
	t.Setenv(settings.ConfigDirEnv, t.TempDir())
	t.Setenv(settings.LegacyConfigDirEnv, t.TempDir())
	body := []byte("alpha\nbeta\n")
	doc := openDocumentBytes(t, body)
	canonical := indexCachePath(doc.Path())
	legacy, ok := legacyCentralIndexCachePath(doc.Path())
	if !ok {
		t.Fatal("legacy test root unavailable")
	}
	untouched := []string{
		canonical + ".tmp",
		filepath.Join(filepath.Dir(canonical), "notes"+indexCacheSuffix),
		filepath.Join(filepath.Dir(canonical), strings.Repeat("a", 64)+indexCacheSuffix),
		filepath.Join(filepath.Dir(canonical), "nested", filepath.Base(canonical)),
		legacy,
		legacyIndexCachePath(doc.Path()),
	}
	for _, name := range untouched {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("unrelated"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := doc.StartIndexing(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(canonical)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	if bytes.Contains(data, []byte(filepath.Base(doc.Path()))) || bytes.Contains(data, []byte(hex.EncodeToString(digest[:]))) {
		t.Fatal("cache retained the source filename or unscoped digest")
	}
	epoch := indexCacheEpoch.Load()
	if removed, err := ClearIndexCache(); err != nil || removed != 1 {
		t.Fatalf("clear = %d, %v", removed, err)
	}
	if err := publishIndexCache(canonical, doc.Path(), doc.size, doc.mtime, doc.indexSampleHash, doc.idx.Snapshot(), true, epoch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(canonical); !os.IsNotExist(err) {
		t.Fatalf("stale job republished a cleared cache: %v", err)
	}
	for _, name := range untouched {
		if data, err := os.ReadFile(name); err != nil || string(data) != "unrelated" {
			t.Fatalf("unexpected change to %q: %v", name, err)
		}
	}
	if removed, err := ClearIndexCache(); err != nil || removed != 0 {
		t.Fatalf("repeat clear = %d, %v", removed, err)
	}
}

func TestClearIndexCacheRejectsLinkedDirectory(t *testing.T) {
	root := t.TempDir()
	t.Setenv(settings.ConfigDirEnv, root)
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "cache")); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if removed, err := ClearIndexCache(); !errors.Is(err, persistfile.ErrUnsafePath) || removed != 0 {
		t.Fatalf("linked cache clear = %d, %v", removed, err)
	}
}
