package secret

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"

	"novera/internal/persistfile"
)

// persistLocked stages and verifies a complete candidate before publishing it.
// published is true once the atomic replacement occurred, including the rare
// case where the subsequent directory sync reports an error. Callers use that
// bit to keep memory consistent with the file visible to this process.
func (s *Store) persistLocked(data map[string]string) (published bool, err error) {
	if s.healthErr != nil {
		return false, s.healthErr
	}
	if err := validateSecretData(data); err != nil {
		return false, fmt.Errorf("refuse to persist invalid secret store: %w", err)
	}
	if err := inspectSecretStorePath(s.path); err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return false, err
	}
	if err := inspectSecretStorePath(s.path); err != nil {
		return false, err
	}
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return false, err
	}
	encoded, err := parseSecretStore(b)
	if err != nil {
		return false, fmt.Errorf("refuse to persist invalid secret store: %w", err)
	}
	if !maps.Equal(encoded, data) {
		return false, errors.New("refuse to persist secret store: JSON round-trip changed candidate semantics")
	}
	f, err := persistfile.CreateStage(filepath.Dir(s.path), ".secrets-*.tmp")
	if err != nil {
		return false, err
	}
	tmp := f.Name()
	defer persistfile.CleanupStage(f)()
	if err := f.Chmod(0o600); err != nil {
		return false, fmt.Errorf("set staged secret-store permissions: %w", err)
	}
	n, err := f.Write(b)
	if err != nil {
		return false, fmt.Errorf("write staged secret store: %w", err)
	}
	if n != len(b) {
		return false, fmt.Errorf("write staged secret store: short write (%d of %d bytes)", n, len(b))
	}
	if err := f.Sync(); err != nil {
		return false, fmt.Errorf("sync staged secret store: %w", err)
	}
	if err := persistfile.KeepStage(f); err != nil {
		return false, fmt.Errorf("prepare staged secret store: %w", err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("close staged secret store: %w", err)
	}
	if s.hooks.staged != nil {
		if err := s.hooks.staged(tmp); err != nil {
			return false, fmt.Errorf("inspect staged secret store: %w", err)
		}
	}
	verify, err := readSecretStoreFile(tmp)
	if err != nil {
		return false, fmt.Errorf("verify staged secret store: %w", err)
	}
	if !bytes.Equal(verify, b) {
		return false, errors.New("verify staged secret store: bytes differ from encoded candidate")
	}
	verifiedData, err := parseSecretStore(verify)
	if err != nil {
		return false, fmt.Errorf("verify staged secret-store schema: %w", err)
	}
	if !maps.Equal(verifiedData, data) {
		return false, errors.New("verify staged secret store: decoded map differs from candidate")
	}
	if err := inspectSecretStorePath(s.path); err != nil {
		return false, err
	}
	replace := s.hooks.replace
	if replace == nil {
		replace = replaceSecretFile
	}
	if err := replace(tmp, s.path); err != nil {
		return false, fmt.Errorf("publish staged secret store: %w", err)
	}
	published = true
	syncDir := s.hooks.syncDir
	if syncDir == nil {
		syncDir = syncSecretDirectory
	}
	if err := syncDir(s.path); err != nil {
		return true, fmt.Errorf("sync secret-store directory: %w", err)
	}
	return true, nil
}

func syncSecretDirectory(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil && runtime.GOOS != "windows" {
		return err
	}
	return nil
}

func cloneData(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for ref, value := range in {
		out[ref] = value
	}
	return out
}
