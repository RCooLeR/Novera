package secret

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// CanResetUnreadable excludes missing stores, transient backend failures,
// unsupported file sizes and unsafe paths. Ordinary writes stay blocked.
func (s *Store) CanResetUnreadable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canResetLocked()
}

func (s *Store) canResetLocked() bool {
	_, _, err := s.validateLocked(nil)
	return errors.Is(err, ErrStoreCorrupt) && !errors.Is(err, errSecretStoreTooLarge)
}

// ResetUnreadable moves the original bytes intact. The caller cannot choose
// a source or destination. Creating a private directory reserves a unique
// backup name without replacing any previous recovery evidence.
func (s *Store) ResetUnreadable() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.canResetLocked() {
		return "", errors.New("only a confirmed unreadable credential store can be reset")
	}
	before, err := os.Lstat(s.path)
	if err != nil {
		return "", err
	}
	raw, err := readSecretStoreFile(s.path)
	if err != nil {
		return "", err
	}
	if !s.matchesUnreadableLocked(raw) {
		return "", errors.New("the credential file has changed or become readable, restart Novera to reload it")
	}
	if err := inspectSecretStorePath(s.path); err != nil {
		return "", err
	}
	now, err := os.Lstat(s.path)
	if err != nil || !os.SameFile(before, now) || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
		return "", errors.New("the credential file changed during recovery")
	}
	prefix := "credentials-unreadable-" + time.Now().UTC().Format("20060102T150405Z") + "-"
	dir, err := os.MkdirTemp(filepath.Dir(s.path), prefix)
	if err != nil {
		return "", fmt.Errorf("reserve credential backup directory: %w", err)
	}
	if err := os.Rename(s.path, filepath.Join(dir, filepath.Base(s.path))); err != nil {
		return "", fmt.Errorf("preserve the unreadable credential file: %w", err)
	}
	s.data = map[string]string{}
	s.healthErr = nil
	s.malformedDigest = [32]byte{}
	return filepath.Base(dir), nil
}

func (s *Store) matchesUnreadableLocked(raw []byte) bool {
	if s.malformedDigest != [32]byte{} {
		return sha256.Sum256(raw) == s.malformedDigest
	}
	data, err := parseSecretStore(raw)
	if err != nil || !maps.Equal(s.data, data) {
		return false
	}
	// A key or provider may have recovered since the original failure.
	_, _, err = s.validateDataLocked(data, nil, false)
	return errors.Is(err, ErrCiphertextAuthentication)
}
