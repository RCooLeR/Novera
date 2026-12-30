package artifacts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"novera/internal/jsonsafe"
	"novera/internal/paths"
)

func (s *Service) storePath() (string, error) {
	root := strings.TrimSpace(s.ws.Root())
	if root == "" {
		return "", errors.New("open a folder first")
	}
	root, err := canonicalRegistryRoot(root)
	if err != nil {
		return "", fmt.Errorf("resolve artifact workspace root: %w", err)
	}
	registryDir := filepath.Join(root, ".novera")
	resolved, err := paths.Resolve(root, ".novera")
	if err != nil {
		return "", fmt.Errorf("resolve artifact registry path: %w", err)
	}
	if !sameRegistryPath(registryDir, resolved) {
		return "", fmt.Errorf("%w: %q does not resolve to its workspace-local location", ErrRegistryUnsafePath, registryDir)
	}
	if err := rejectLinkedRegistryDir(registryDir); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect artifact registry directory: %w", err)
	}
	// The primary file itself is inspected by readRegistryFile. Keeping that
	// check there ensures a linked primary is reported as both unsafe and
	// corrupt evidence, while the directory boundary remains fail-closed here.
	return filepath.Join(registryDir, "artifacts.json"), nil
}

func sameRegistryPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func rejectLinkedRegistryDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %q", ErrRegistryUnsafePath, dir)
	}
	resolved, linked, err := registryPathLinkStatus(dir)
	if err != nil {
		return err
	}
	if linked {
		return fmt.Errorf("%w: %q resolves to %q", ErrRegistryUnsafePath, dir, resolved)
	}
	return nil
}

func (s *Service) load() ([]Artifact, error) {
	state, err := s.loadState()
	if err != nil {
		return nil, err
	}
	return state.artifacts, nil
}

func (s *Service) loadState() (registryState, error) {
	p, err := s.storePath()
	if err != nil {
		return registryState{}, err
	}
	state := registryState{path: p, artifacts: []Artifact{}}
	b, err := readRegistryFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			lastGoodPath := p + registryLastGoodSuffix
			if _, backupErr := os.Stat(lastGoodPath); backupErr == nil {
				return registryState{}, &RegistryCorruptionError{
					Path:              p,
					LastKnownGoodPath: verifiedRegistryPath(lastGoodPath),
					Cause:             errors.New("primary registry is missing while a recovery copy still exists"),
				}
			} else if !os.IsNotExist(backupErr) {
				return registryState{}, &RegistryCorruptionError{
					Path:  p,
					Cause: fmt.Errorf("inspect recovery copy %q: %w", lastGoodPath, backupErr),
				}
			}
			return state, nil
		}
		return registryState{}, &RegistryCorruptionError{
			Path:              p,
			LastKnownGoodPath: verifiedRegistryPath(p + registryLastGoodSuffix),
			Cause:             err,
		}
	}
	out, err := parseRegistry(b)
	if err != nil {
		return registryState{}, &RegistryCorruptionError{
			Path:              p,
			LastKnownGoodPath: verifiedRegistryPath(p + registryLastGoodSuffix),
			Cause:             err,
		}
	}
	state.artifacts = out
	state.raw = b
	state.exists = true
	return state, nil
}

func readRegistryFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: registry file %q is a symbolic link or reparse point", ErrRegistryUnsafePath, path)
	}
	if resolved, linked, linkErr := registryPathLinkStatus(path); linkErr != nil {
		return nil, linkErr
	} else if linked {
		return nil, fmt.Errorf("%w: registry file %q resolves to %q", ErrRegistryUnsafePath, path, resolved)
	}
	if !registryRegularMode(info.Mode()) {
		return nil, fmt.Errorf("%w: registry file %q is not a regular file", ErrRegistryUnsafePath, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	openedInfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !registryOpenedRegular(f, openedInfo) {
		return nil, fmt.Errorf("%w: opened registry file %q is not regular", ErrRegistryUnsafePath, path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRegistryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxRegistryBytes {
		return nil, fmt.Errorf("registry exceeds the %d-byte safety limit", maxRegistryBytes)
	}
	return b, nil
}

func parseRegistry(data []byte) ([]Artifact, error) {
	if len(data) > maxRegistryBytes {
		return nil, fmt.Errorf("registry exceeds the %d-byte safety limit", maxRegistryBytes)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("registry JSON is not valid UTF-8")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("registry is empty")
	}
	var list []Artifact
	switch trimmed[0] {
	case '[':
		// Compatibility with the unversioned array written by Novera <= 0.1.
		if err := jsonsafe.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("decode legacy registry: %w", err)
		}
	case '{':
		var raw struct {
			Version   *int            `json:"version"`
			Artifacts json.RawMessage `json:"artifacts"`
		}
		if err := jsonsafe.Unmarshal(trimmed, &raw); err != nil {
			return nil, fmt.Errorf("decode registry envelope: %w", err)
		}
		if raw.Version == nil {
			return nil, errors.New("registry version is required")
		}
		if *raw.Version != registryVersion {
			return nil, fmt.Errorf("unsupported registry version %d (supported version is %d)", *raw.Version, registryVersion)
		}
		if len(raw.Artifacts) == 0 || bytes.Equal(bytes.TrimSpace(raw.Artifacts), []byte("null")) {
			return nil, errors.New("registry artifacts array is required")
		}
		if err := jsonsafe.Unmarshal(raw.Artifacts, &list); err != nil {
			return nil, fmt.Errorf("decode registry artifacts: %w", err)
		}
	default:
		return nil, errors.New("registry must be a versioned object or legacy array")
	}
	if list == nil {
		return nil, errors.New("registry artifacts must be an array, not null")
	}
	if len(list) > maxRegistryArtifacts {
		return nil, fmt.Errorf("registry contains %d artifacts, exceeding the %d-entry safety limit", len(list), maxRegistryArtifacts)
	}
	ids := make(map[string]struct{}, len(list))
	sources := 0
	for i := range list {
		sources += len(list[i].Sources)
		if sources > maxRegistrySources {
			return nil, fmt.Errorf("registry exceeds the %d-source safety limit", maxRegistrySources)
		}
		if err := validateArtifactStrings(list[i]); err != nil {
			return nil, fmt.Errorf("artifact %d: %w", i, err)
		}
		id := strings.TrimSpace(list[i].ID)
		path := strings.TrimSpace(list[i].Path)
		if id == "" {
			return nil, fmt.Errorf("artifact %d has no id", i)
		}
		if path == "" {
			return nil, fmt.Errorf("artifact %q has no path", id)
		}
		if list[i].ID != id || list[i].Path != path {
			return nil, fmt.Errorf("artifact %q has non-canonical id or path whitespace", id)
		}
		if _, exists := ids[id]; exists {
			return nil, fmt.Errorf("artifact id %q is duplicated", id)
		}
		ids[id] = struct{}{}
	}
	return list, nil
}

func validateArtifactStrings(a Artifact) error {
	if err := validateArtifactPath(a.Path); err != nil {
		return fmt.Errorf("artifact path: %w", err)
	}
	for i, source := range a.Sources {
		if err := validateArtifactPath(source); err != nil {
			return fmt.Errorf("source %d: %w", i, err)
		}
	}
	values := []struct {
		label string
		value string
		limit int
	}{
		{"id", a.ID, maxArtifactFieldBytes},
		{"kind", a.Kind, maxArtifactFieldBytes},
		{"title", a.Title, maxArtifactFieldBytes},
		{"path", a.Path, maxArtifactFieldBytes},
		{"tool", a.Tool, maxArtifactFieldBytes},
		{"note", a.Note, maxArtifactNoteBytes},
	}
	if len(a.Sources) > maxArtifactSources {
		return fmt.Errorf("source count exceeds the safety limit of %d", maxArtifactSources)
	}
	for i, source := range a.Sources {
		values = append(values, struct {
			label string
			value string
			limit int
		}{fmt.Sprintf("source %d", i), source, maxArtifactFieldBytes})
	}
	total := 0
	for _, item := range values {
		if !utf8.ValidString(item.value) {
			return fmt.Errorf("%s is not valid UTF-8", item.label)
		}
		if len(item.value) > item.limit {
			return fmt.Errorf("%s exceeds the %d-byte safety limit", item.label, item.limit)
		}
		total += len(item.value)
		if total > maxArtifactTextBytes {
			return fmt.Errorf("artifact text exceeds the aggregate %d-byte safety limit", maxArtifactTextBytes)
		}
	}
	return nil
}

func validateArtifactPath(path string) error {
	if len(path) > maxArtifactPathBytes {
		return fmt.Errorf("path exceeds the %d-byte safety limit", maxArtifactPathBytes)
	}
	// Count before cleaning: even redundant components cost SecureJoin work.
	if strings.Count(strings.ReplaceAll(path, "\\", "/"), "/")+1 > maxArtifactPathComponents {
		return fmt.Errorf("path exceeds the %d-component safety limit", maxArtifactPathComponents)
	}
	return nil
}
