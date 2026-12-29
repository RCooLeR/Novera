package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"unicode/utf8"

	"novera/internal/jsonsafe"
	"novera/internal/persistfile"
)

// loadLocked reads and normalizes settings and sanitizes the persisted LLM
// credential handle. Legacy plaintext is never copied automatically.
func (s *Service) loadLocked() (out Settings, changed bool, deleteAfter string) {
	out = defaults()
	if s.loadErr != nil {
		return out, false, ""
	}
	data, err := persistfile.Read(s.path, maxSettingsBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, false, ""
		}
		s.latchLoadError(err)
		return out, false, ""
	}
	if err := decodeSettings(data, &out); err != nil {
		// Leave the primary byte-for-byte in place. Renaming first and then falling
		// back to defaults allowed a failed rename to be followed by a destructive
		// overwrite. Only an explicit successful retry lifts this guard.
		s.latchLoadError(err)
		return defaults(), false, ""
	}
	if out.RecentWorkspaces == nil {
		out.RecentWorkspaces = []string{}
		changed = true
	}
	if len(out.RecentWorkspaces) > maxRecent {
		out.RecentWorkspaces = append([]string(nil), out.RecentWorkspaces[:maxRecent]...)
		changed = true
	}
	originalLLM := out.LLM
	originalAgent := out.Agent
	originalEditor := out.Editor
	originalUIFontSize := out.UIFontSize
	if out.Theme != "dark" && out.Theme != "light" && out.Theme != "system" {
		// Older builds accepted arbitrary labels. Fall back without blocking
		// access to unrelated settings or rewriting a file just for its theme.
		out.Theme = "system"
	}
	out.LLM = out.LLM.Normalized()
	out.Agent = out.Agent.Normalized()
	out.Editor = out.Editor.Normalized()
	out.UIFontSize = normalizedUIFontSize(out.UIFontSize)
	out.LLM.BaseURL = sanitizeBaseURL(out.LLM.BaseURL)
	if out.LLM != originalLLM || out.Agent != originalAgent || out.Editor != originalEditor || out.UIFontSize != originalUIFontSize {
		changed = true
	}

	ref := strings.TrimSpace(out.LLM.APIKeyRef)
	if ref == "" {
		return out, changed, ""
	}
	var healthErr error
	if _, checked := s.secrets.(checkedSecretStore); !checked {
		healthErr = secretStoreHealth(s.secrets)
	}
	expected, scopeErr := llmCredentialRef(out.LLM)
	if scopeErr != nil {
		out.LLM.APIKeyRef = ""
		return out, true, ""
	}
	if ref == expected {
		if healthErr != nil {
			log.Printf("settings: preserving LLM credential ownership while secret storage is unavailable: %v", healthErr)
			return out, changed, ""
		}
		// A dangling handle is not useful and should not make the UI claim that a
		// credential exists. With no store (unit-only construction), retain the
		// structurally valid handle.
		if s.secrets != nil {
			_, found, readErr := secretStoreGetChecked(s.secrets, ref)
			if readErr != nil {
				log.Printf("settings: preserving LLM credential ownership after checked-read failure: %v", readErr)
				return out, changed, ""
			}
			if !found {
				out.LLM.APIKeyRef = ""
				return out, true, ""
			}
		}
		return out, changed, ""
	}
	if ref != legacyLLMAPIKeyRef {
		// Never reinterpret an arbitrary existing reference as an LLM credential.
		// This is the critical confused-deputy boundary (for example, a DB ref).
		out.LLM.APIKeyRef = ""
		return out, true, ""
	}
	if s.secrets == nil {
		// Preserve the exact historical ownership record. It is not accepted at
		// point of use and can be rebound only by explicit API-key re-entry.
		return out, changed, ""
	}
	if healthErr != nil {
		log.Printf("settings: deferring legacy LLM credential inspection while secret storage is unavailable: %v", healthErr)
		return out, changed, ""
	}
	// Read both possible refs from one authenticated store snapshot when the
	// implementation supports it. If the explicit cross-store replacement was
	// published but the settings metadata was not, old is absent and the exact
	// derived ref is the only safe, deterministic recovery target.
	values, readErr := secretStoreGetManyChecked(s.secrets, []string{legacyLLMAPIKeyRef, expected})
	if readErr != nil {
		log.Printf("settings: deferring legacy LLM credential inspection after checked-read failure: %v", readErr)
		return out, changed, ""
	}
	if value := values[legacyLLMAPIKeyRef]; value != "" {
		// The legacy ciphertext authenticates neither provider nor origin. Never
		// automatically bind it to scope metadata that may have been edited on
		// disk; keep it quarantined and require explicit re-entry.
		log.Printf("settings: legacy LLM credential is preserved but quarantined until the API key is re-entered for the current provider origin")
		return out, changed, ""
	}
	if value := values[expected]; value != "" {
		out.LLM.APIKeyRef = expected
		log.Printf("settings: recovered LLM credential ownership after an interrupted explicit legacy replacement")
		return out, true, ""
	}
	out.LLM.APIKeyRef = ""
	return out, true, ""
}

func decodeSettings(data []byte, out *Settings) error {
	if !utf8.Valid(data) {
		return errors.New("settings JSON is not valid UTF-8")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("settings must be a JSON object")
	}
	// Inspect the envelope first so newer builds get an actionable message
	// even when their extra fields are unknown here. Keep strict decoding.
	var header struct {
		Version int `json:"formatVersion"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	if header.Version < 0 || header.Version > settingsFormatVersion {
		return fmt.Errorf("unsupported settings version %d. Open the file with the Novera version that saved it", header.Version)
	}
	if err := jsonsafe.Unmarshal(data, out); err != nil {
		return err
	}
	return validateSettingsStrings(*out)
}

func validateSettingsStrings(in Settings) error {
	values := []struct {
		label string
		value string
		limit int
	}{
		{"theme", in.Theme, maxSettingsLabelBytes},
		{"last workspace", in.LastWorkspace, maxWorkspacePathBytes},
		{"editor theme", in.Editor.Theme, maxSettingsLabelBytes},
		{"LLM provider", in.LLM.Provider, maxSettingsLabelBytes},
		{"LLM base URL", in.LLM.BaseURL, maxLLMBaseURLBytes},
		{"LLM model", in.LLM.Model, maxLLMModelBytes},
		{"LLM credential reference", in.LLM.APIKeyRef, maxSettingsLabelBytes},
	}
	for i, recent := range in.RecentWorkspaces {
		values = append(values, struct {
			label string
			value string
			limit int
		}{fmt.Sprintf("recent workspace %d", i), recent, maxWorkspacePathBytes})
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
	if s.loadErr != nil {
		return
	}
	s.loadErr = fmt.Errorf("settings file %q could not be safely loaded (%v). It was left unchanged and settings mutations are blocked. Check the file, then select Retry in Settings", s.path, cause)
	s.setIndexCacheLocked(false)
	log.Printf("settings: %v", s.loadErr)
}

// Load returns the persisted settings, falling back to defaults for any missing
// fields or if no file exists yet. Legacy credentials remain quarantined; the
// only legacy metadata repair recognizes an already-completed explicit
// replacement whose settings-file publication was interrupted.
func (s *Service) Load() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadNormalizedLocked()
}

func (s *Service) loadNormalizedLocked() Settings {
	out, changed, deleteAfter := s.loadLocked()
	if changed {
		if err := s.saveLocked(out); err != nil {
			log.Printf("settings: could not persist sanitized LLM credential ownership: %v", err)
			return out
		}
	}
	if deleteAfter != "" && s.secrets != nil {
		if err := s.secrets.Delete(deleteAfter); err != nil {
			log.Printf("settings: could not delete migrated legacy LLM credential %q: %v", deleteAfter, err)
		}
	}
	return out
}

// LoadError returns the latched, actionable persistence diagnostic, if any.
// Load itself remains a best-effort read for startup compatibility, while this
// separate bound method lets the renderer distinguish defaults from a corrupt
// or unsafe primary file.
func (s *Service) LoadError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr == nil {
		return ""
	}
	return s.loadErr.Error()
}

// Save persists the full settings object atomically.
func (s *Service) Save(in Settings) error {
	switch in.Theme {
	case "":
		in.Theme = "system"
	case "system", "dark", "light":
	default:
		return errors.New("choose the system, light or dark theme")
	}
	if err := in.LLM.validate(); err != nil {
		return err
	}
	if len(in.RecentWorkspaces) > maxRecent {
		return fmt.Errorf("recent workspace count exceeds the limit of %d", maxRecent)
	}
	if err := validateSettingsStrings(in); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, currentChanged, deleteAfter := s.loadLocked()
	if s.loadErr != nil {
		return s.loadErr
	}
	if currentChanged {
		if err := s.saveLocked(current); err != nil {
			return fmt.Errorf("persist sanitized settings before update: %w", err)
		}
		if deleteAfter != "" && s.secrets != nil {
			if err := s.secrets.Delete(deleteAfter); err != nil {
				log.Printf("settings: could not delete migrated legacy LLM credential %q: %v", deleteAfter, err)
			}
		}
	}

	// A legacy LAN address should not lock the user out of editing unrelated
	// preferences. Validate every change before switching credential owners.
	if next := in.LLM.Normalized().BaseURL; next != current.LLM.BaseURL {
		if err := validateProviderURL(next); err != nil {
			return err
		}
	}
	// APIKeyRef is output-only. Preserve the backend-owned current handle when
	// the submitted provider/origin still maps to exactly the same scope. This
	// includes the one quarantined legacy handle: unrelated whole-object saves
	// must not destroy the ownership evidence that explicit key re-entry needs.
	// Caller-selected refs and endpoint changes are still cleared.
	in.LLM = in.LLM.Normalized()
	in.LLM.BaseURL = sanitizeBaseURL(in.LLM.BaseURL)
	in.LLM.APIKeyRef = ""
	newRef, newErr := llmCredentialRef(in.LLM)
	currentRef, currentErr := llmCredentialRef(current.LLM)
	if newErr == nil && currentErr == nil && newRef == currentRef {
		switch current.LLM.APIKeyRef {
		case currentRef, legacyLLMAPIKeyRef:
			in.LLM.APIKeyRef = current.LLM.APIKeyRef
		}
	}
	if oldRef := current.LLM.APIKeyRef; oldRef != "" && oldRef != in.LLM.APIKeyRef && isLLMAPIKeyRef(oldRef) && s.secrets != nil {
		if err := secretStoreHealth(s.secrets); err != nil {
			return fmt.Errorf("credential storage is unavailable; LLM credential ownership was preserved: %w", err)
		}
	}
	if err := s.saveLocked(in); err != nil {
		return err
	}
	if oldRef := current.LLM.APIKeyRef; oldRef != "" && oldRef != in.LLM.APIKeyRef && isLLMAPIKeyRef(oldRef) && s.secrets != nil {
		if err := s.secrets.Delete(oldRef); err != nil {
			log.Printf("settings: could not delete detached LLM credential %q: %v", oldRef, err)
		}
	}
	return nil
}

func (s *Service) saveLocked(in Settings) error {
	if s.loadErr != nil {
		return s.loadErr
	}
	if in.RecentWorkspaces == nil {
		in.RecentWorkspaces = []string{}
	}
	if len(in.RecentWorkspaces) > maxRecent {
		return fmt.Errorf("recent workspace count exceeds the limit of %d", maxRecent)
	}
	in.LLM = in.LLM.Normalized()
	in.Agent = in.Agent.Normalized()
	in.Editor = in.Editor.Normalized()
	in.UIFontSize = normalizedUIFontSize(in.UIFontSize)
	// Never persist credentials embedded in the LLM base URL.
	in.LLM.BaseURL = sanitizeBaseURL(in.LLM.BaseURL)
	if err := validateSettingsStrings(in); err != nil {
		return err
	}
	in.FormatVersion = settingsFormatVersion
	data, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxSettingsBytes {
		return fmt.Errorf("settings would exceed the %d-byte safety limit", maxSettingsBytes)
	}
	if err := persistfile.WriteAtomic(s.path, data, 0o600); err != nil {
		return err
	}
	s.setIndexCacheLocked(!in.DisableIndexCache)
	return nil
}
