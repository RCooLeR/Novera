package db

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"unicode/utf8"

	"novera/internal/jsonsafe"
	"novera/internal/persistfile"
)

func (s *Service) load() {
	// A load failure is deliberately latched for this Service lifetime. Retrying
	// in-place would let later mutations overwrite the only copy of evidence
	// after a transient or operator-visible storage problem.
	if s.loadErr != "" {
		return
	}
	b, err := persistfile.Read(s.path, maxProfilesSize)
	if err != nil {
		if !os.IsNotExist(err) {
			s.latchLoadError(err)
		}
		return
	}
	loaded, err := decodeProfiles(b)
	if err != nil {
		s.latchLoadError(err)
		return
	}
	s.profiles = loaded
	originalProfiles := append([]Profile(nil), s.profiles...)
	changed, deleteAfter := s.sanitizeLoadedCredentialRefsLocked()
	if changed {
		if err := s.persistLocked(); err != nil {
			if !persistfile.IsPublished(err) {
				s.profiles = originalProfiles
			}
			s.latchPersistenceError(fmt.Errorf("persist sanitized credential ownership: %w", err))
			log.Printf("db: could not persist sanitized credential ownership: %v", err)
			return
		}
	}
	for _, ref := range deleteAfter {
		if err := s.secrets.Delete(ref); err != nil {
			log.Printf("db: could not delete migrated legacy credential %q: %v", ref, err)
		}
	}
}

// decodeProfiles enforces the object-count limit while decoding, rather than
// unmarshalling an attacker-sized array and checking its length afterward.
// That makes the 4 MiB acquisition limit useful against allocation
// amplification from inputs such as millions of empty objects.
func decodeProfiles(b []byte) ([]Profile, error) {
	if !utf8.Valid(b) {
		return nil, errors.New("database profiles JSON is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	opening, ok := tok.(json.Delim)
	if !ok || opening != '[' {
		return nil, errors.New("database profiles must be a JSON array")
	}
	profiles := make([]Profile, 0)
	ids := make(map[string]struct{})
	for dec.More() {
		if len(profiles) >= maxProfiles {
			return nil, fmt.Errorf("profile count exceeds the safety limit of %d", maxProfiles)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		var p Profile
		if err := jsonsafe.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("profile %d: %w", len(profiles), err)
		}
		if err := validateProfileStrings(p); err != nil {
			return nil, fmt.Errorf("profile %d: %w", len(profiles), err)
		}
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return nil, fmt.Errorf("profile %d has no id", len(profiles))
		}
		if _, exists := ids[id]; exists {
			return nil, fmt.Errorf("profile id %q is duplicated", id)
		}
		ids[id] = struct{}{}
		if strings.TrimSpace(p.Name) == "" {
			return nil, fmt.Errorf("profile %q has no name", id)
		}
		if !validKind(strings.ToLower(strings.TrimSpace(p.Kind))) {
			return nil, fmt.Errorf("profile %q has unsupported kind %q", id, p.Kind)
		}
		if p.ID != id || p.Kind != strings.ToLower(strings.TrimSpace(p.Kind)) || p.SecretRef != strings.TrimSpace(p.SecretRef) {
			return nil, fmt.Errorf("profile %q contains non-canonical id, kind, or credential reference whitespace/casing", id)
		}
		if p.Password != "" {
			return nil, fmt.Errorf("profile %q contains a plaintext password; remove it from the profile file and re-enter it through Novera", id)
		}
		if p.RemovePassword {
			return nil, fmt.Errorf("profile %q contains a password removal request in saved metadata", id)
		}
		profiles = append(profiles, p)
	}
	closing, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := closing.(json.Delim); !ok || delim != ']' {
		return nil, errors.New("database profiles JSON array is not terminated")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, errors.New("unexpected content after database profiles array")
		}
		return nil, err
	}
	return profiles, nil
}

func validateProfileStrings(p Profile) error {
	values := []struct {
		label string
		value string
		limit int
	}{
		{"id", p.ID, maxProfileField},
		{"name", p.Name, maxProfileField},
		{"kind", p.Kind, maxProfileField},
		{"file", p.File, maxProfileField},
		{"host", p.Host, maxProfileField},
		{"database", p.Database, maxProfileField},
		{"user", p.User, maxProfileField},
		{"TLS mode", p.SSLMode, maxProfileField},
		{"credential reference", p.SecretRef, maxProfileField},
		{"password", p.Password, maxDBPassword},
	}
	for _, item := range values {
		if !utf8.ValidString(item.value) {
			return fmt.Errorf("%s is not valid UTF-8", item.label)
		}
		if len(item.value) > item.limit {
			return fmt.Errorf("%s exceeds the %d-byte safety limit", item.label, item.limit)
		}
	}
	return nil
}

func (s *Service) latchLoadError(cause error) {
	s.profiles = []Profile{}
	s.loadErr = fmt.Sprintf("Your saved database connections could not be safely loaded (%v). The original file was left unchanged, and connection profile changes are blocked until it is repaired and Novera is restarted.", cause)
	log.Printf("db: profiles file %s could not be safely loaded; left unchanged and blocked mutations: %v", s.path, cause)
}

func (s *Service) latchPersistenceError(cause error) {
	s.loadErr = fmt.Sprintf("Your saved database connections could not be safely finalized (%v). Connection profile changes are blocked until the file is inspected and Novera is restarted.", cause)
	log.Printf("db: profiles file %s could not be safely finalized; blocked mutations: %v", s.path, cause)
}

// LoadError returns a user-facing message when saved profiles could not be
// safely loaded or finalized. Mutations stay blocked for this Service lifetime
// so the on-disk state cannot be overwritten after an uncertain load outcome.
func (s *Service) LoadError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadErr
}

func (s *Service) persistLocked() error {
	if s.loadErr != "" {
		return errors.New(s.loadErr)
	}
	if len(s.profiles) > maxProfiles {
		return fmt.Errorf("profile count %d exceeds the safety limit of %d", len(s.profiles), maxProfiles)
	}
	b, err := json.MarshalIndent(s.profiles, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > maxProfilesSize {
		return fmt.Errorf("database profiles would exceed the %d-byte safety limit", maxProfilesSize)
	}
	writeAtomic := s.writeAtomic
	if writeAtomic == nil {
		writeAtomic = persistfile.WriteAtomic
	}
	return writeAtomic(s.path, b, 0o600)
}
