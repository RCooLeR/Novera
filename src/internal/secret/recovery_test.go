package secret

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCredentialRecoveryRequiresUnchangedUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.json")
	store := &Store{path: path}
	original := []byte("{broken")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(original)
	store.load()
	if !store.CanResetUnreadable() {
		t.Fatal("a malformed store should offer explicit recovery")
	}
	write([]byte("{}"))
	if _, err := store.ResetUnreadable(); err == nil {
		t.Fatal("accepted a replaced store")
	}
	write(original)
	store.load()
	backup, err := store.ResetUnreadable()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsLocal(backup) || filepath.Base(backup) != backup {
		t.Fatal("backup name must be a single component")
	}
	saved, err := os.ReadFile(filepath.Join(dir, backup, "secrets.json"))
	if err != nil || !bytes.Equal(saved, original) {
		t.Fatal("credential evidence changed")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected an empty active store")
	}
	if _, err := store.ResetUnreadable(); err == nil {
		t.Fatal("reset allowed without a current corruption")
	}
	write([]byte("{}"))
	store.load()
	if store.CanResetUnreadable() {
		t.Fatal("offered recovery for a working credential file")
	}
	store.healthErr = errors.New("temporary access failure")
	if _, err := store.ResetUnreadable(); err == nil {
		t.Fatal("transient read failure allowed a reset")
	}
}

func TestCredentialRecoveryRechecksAuthentication(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.json")
	evidence := []byte(`{"fixture":"` + strings.Repeat("QUJD", 64) + `"}`)
	if err := os.WriteFile(path, evidence, 0o600); err != nil {
		t.Fatal(err)
	}
	store := &Store{path: path}
	store.load()
	if store.healthErr != nil {
		t.Fatal("test fixture must parse before authentication")
	}
	var failure error = ErrCiphertextAuthentication
	store.hooks.decryptSession = func(bool) (ciphertextDecryptor, error) {
		return func(ciphertextRecord, string) (string, error) { return "", failure }, nil
	}
	if !store.CanResetUnreadable() {
		t.Fatal("expected an authentication failure")
	}
	failure = nil
	if _, err := store.ResetUnreadable(); err == nil {
		t.Fatal("a recovered store must stay in place")
	}
	failure = ErrCiphertextAuthentication
	if _, err := store.ResetUnreadable(); err != nil {
		t.Fatal(err)
	}
	if len(store.data) != 0 || store.healthErr != nil {
		t.Fatal("the replacement store did not start empty")
	}
}

func TestCredentialRecoveryRefusesSymlinkSwap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := &Store{path: path}
	store.load()
	original := filepath.Join(dir, "original")
	if err := os.Rename(path, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(original, path); err != nil {
		t.Skip("symlinks unavailable in this test environment")
	}
	if _, err := store.ResetUnreadable(); !errors.Is(err, ErrStoreUnsafePath) {
		t.Fatal("credential recovery followed a substituted link")
	}
}
