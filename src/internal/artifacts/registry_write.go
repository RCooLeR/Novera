package artifacts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"novera/internal/persistfile"
)

func verifiedRegistryPath(path string) string {
	b, err := readRegistryFile(path)
	if err != nil {
		return ""
	}
	if _, err := parseRegistry(b); err != nil {
		return ""
	}
	return path
}

func (s *Service) saveLocked(list []Artifact, expected registryState) error {
	if expected.path == "" {
		return errors.New("artifact registry state has no path")
	}
	// Do not persist the computed fields.
	clean := make([]Artifact, len(list))
	copy(clean, list)
	for i := range clean {
		if err := validateArtifactStrings(clean[i]); err != nil {
			return fmt.Errorf("refuse unsafe artifact %d: %w", i, err)
		}
		clean[i].Stale = false
		clean[i].Missing = false
	}
	b, err := json.MarshalIndent(registryEnvelope{Version: registryVersion, Artifacts: clean}, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > maxRegistryBytes {
		return fmt.Errorf("artifact registry would exceed the %d-byte safety limit", maxRegistryBytes)
	}
	if _, err := parseRegistry(b); err != nil {
		return fmt.Errorf("verify encoded artifact registry: %w", err)
	}
	if err := registryUnchanged(expected, false); err != nil {
		return err
	}
	currentPath, err := s.storePath()
	if err != nil {
		return err
	}
	if !sameRegistryPath(currentPath, expected.path) {
		return fmt.Errorf("%w: workspace registry location changed during the operation", ErrRegistryConcurrentChange)
	}
	if err := prepareRegistryDirectory(filepath.Dir(expected.path)); err != nil {
		return err
	}
	writer := s.writeRegistry
	if writer == nil {
		writer = atomicWriteRegistry
	}
	// A first registry has no previous version to preserve. Publishing a backup
	// before that first primary could leave a recovery-only state after failure,
	// which correctly looks corrupt on the next load and blocks every retry.
	if expected.exists {
		lastGoodPath := expected.path + registryLastGoodSuffix
		if err := writer(lastGoodPath, expected.raw); err != nil {
			return fmt.Errorf("preserve last-known-good artifact registry %q: %w", lastGoodPath, err)
		}
	}
	// A fault or external writer may have changed the primary while the backup
	// was being published. Recheck immediately before the primary replacement.
	if err := registryUnchanged(expected, true); err != nil {
		return err
	}
	if err := writer(expected.path, b); err != nil {
		return fmt.Errorf("publish artifact registry %q: %w", expected.path, err)
	}
	return nil
}

func registryUnchanged(expected registryState, allowExpectedBackup bool) error {
	current, err := readRegistryFile(expected.path)
	if !expected.exists {
		if os.IsNotExist(err) {
			if _, backupErr := os.Stat(expected.path + registryLastGoodSuffix); backupErr == nil && !allowExpectedBackup {
				return fmt.Errorf("%w: last-known-good file appeared before initial publish", ErrRegistryConcurrentChange)
			} else if backupErr != nil && !os.IsNotExist(backupErr) {
				return fmt.Errorf("check artifact registry recovery file: %w", backupErr)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("check artifact registry before initial publish: %w", err)
		}
		return fmt.Errorf("%w: primary appeared before initial publish", ErrRegistryConcurrentChange)
	}
	if err != nil {
		return fmt.Errorf("%w: read current primary: %v", ErrRegistryConcurrentChange, err)
	}
	if !bytes.Equal(current, expected.raw) {
		return fmt.Errorf("%w: primary bytes no longer match the loaded registry", ErrRegistryConcurrentChange)
	}
	return nil
}

func atomicWriteRegistry(path string, data []byte) error {
	if _, err := parseRegistry(data); err != nil {
		return fmt.Errorf("refuse to write invalid registry data: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := rejectLinkedRegistryDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := persistfile.CreateStage(filepath.Dir(path), ".artifacts-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer persistfile.CleanupStage(f)()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := persistfile.KeepStage(f); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	verify, err := readRegistryFile(tmp)
	if err != nil {
		return fmt.Errorf("verify staged registry: %w", err)
	}
	if !bytes.Equal(verify, data) {
		return errors.New("verify staged registry: bytes differ from encoded registry")
	}
	if _, err := parseRegistry(verify); err != nil {
		return fmt.Errorf("verify staged registry schema: %w", err)
	}
	if err := persistfile.Rename(tmp, path); err != nil {
		return err
	}
	return syncRegistryDirectory(path)
}

func syncRegistryDirectory(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		// Go's Windows directory handle support is not reliable under all host
		// security policies (notably race-instrumented test binaries). The rename
		// has already succeeded and directory Sync is best-effort on Windows.
		if runtime.GOOS == "windows" {
			return nil
		}
		return err
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil && runtime.GOOS != "windows" {
		return err
	}
	return nil
}

// Initialize only directories we create. An existing directory may have
// deliberate version-control rules that must stay under the owner's control.
func prepareRegistryDirectory(dir string) error {
	err := os.Mkdir(dir, 0o700)
	if errors.Is(err, os.ErrExist) {
		return rejectLinkedRegistryDir(dir)
	}
	if err != nil {
		return err
	}
	if err := rejectLinkedRegistryDir(dir); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.OpenFile(".gitignore", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("protect local workspace metadata: %w", err)
	}
	_, writeErr := file.WriteString("*\n")
	return errors.Join(writeErr, file.Close())
}
