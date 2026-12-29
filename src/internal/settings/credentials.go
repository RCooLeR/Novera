package settings

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"novera/internal/persistfile"
)

// SetLLMAPIKey stores an API key under the backend-owned ref for the currently
// persisted provider/origin and attaches that ref to settings. The renderer
// supplies only the new value; it cannot select or reattach an existing ref.
func (s *Service) SetLLMAPIKey(value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.secrets == nil {
		return errors.New("credential storage is unavailable")
	}
	out, changed, deleteAfter := s.loadLocked()
	if s.loadErr != nil {
		return s.loadErr
	}
	if changed {
		if err := s.saveLocked(out); err != nil {
			return fmt.Errorf("persist sanitized settings before credential update: %w", err)
		}
		if deleteAfter != "" {
			if err := s.secrets.Delete(deleteAfter); err != nil {
				log.Printf("settings: could not delete migrated legacy LLM credential %q: %v", deleteAfter, err)
			}
		}
	}
	ref, err := llmCredentialRef(out.LLM)
	if err != nil {
		return err
	}
	if value == "" {
		if err := secretStoreHealth(s.secrets); err != nil {
			return fmt.Errorf("credential storage is unavailable; the LLM credential remains attached: %w", err)
		}
		return s.deleteLLMAPIKeyLocked(out)
	}
	priorRef := strings.TrimSpace(out.LLM.APIKeyRef)
	var oldValue string
	var hadOld bool
	replacedLegacy := priorRef == legacyLLMAPIKeyRef
	if replacedLegacy {
		replacer, ok := s.secrets.(replacingSecretStore)
		if !ok {
			return errors.New("credential storage cannot atomically replace the quarantined legacy LLM credential")
		}
		if err := replacer.Replace(priorRef, ref, value); err != nil {
			return fmt.Errorf("replace quarantined legacy LLM credential: %w", err)
		}
	} else {
		oldValue, hadOld, err = secretStoreGetChecked(s.secrets, ref)
		if err != nil {
			return fmt.Errorf("credential storage is unavailable; no LLM credential was changed: %w", err)
		}
		if err := s.secrets.Set(ref, value); err != nil {
			return err
		}
	}
	out.LLM.APIKeyRef = ref
	if err := s.saveLocked(out); err != nil {
		// Best-effort compensation keeps a settings-write failure from silently
		// replacing the credential used by the still-persisted configuration. If
		// the new settings bytes were already published, compensation would instead
		// create a dangling reference, so keep both stores aligned and report the
		// durability error.
		// Atomic legacy replacement intentionally remains forward-committed. Its
		// old ref is already gone, and loadLocked can idempotently attach the exact
		// derived ref after a pre-publication settings failure. Reversing it here
		// could also destroy a pre-existing destination credential.
		if !replacedLegacy && !persistfile.IsPublished(err) {
			if hadOld {
				_ = s.secrets.Set(ref, oldValue)
			} else {
				_ = s.secrets.Delete(ref)
			}
		}
		return err
	}
	return nil
}

func (s *Service) deleteLLMAPIKeyLocked(out Settings) error {
	ref := strings.TrimSpace(out.LLM.APIKeyRef)
	if expected, err := llmCredentialRef(out.LLM); err != nil || (ref != expected && ref != legacyLLMAPIKeyRef) {
		// Never let caller-controlled/foreign references influence deletion. The
		// exact quarantined legacy ref is deliberately allowed so users can free
		// its slot before re-entering a credential for the current origin.
		ref = ""
	}
	out.LLM.APIKeyRef = ""
	if err := s.saveLocked(out); err != nil {
		return err
	}
	if ref != "" && isLLMAPIKeyRef(ref) {
		return s.secrets.Delete(ref)
	}
	return nil
}

// DeleteLLMAPIKey detaches then removes only the current provider-owned key.
func (s *Service) DeleteLLMAPIKey() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out, changed, deleteAfter := s.loadLocked()
	if s.loadErr != nil {
		return s.loadErr
	}
	if s.secrets == nil {
		return errors.New("credential storage is unavailable")
	}
	if err := secretStoreHealth(s.secrets); err != nil {
		return fmt.Errorf("credential storage is unavailable; the LLM credential remains attached: %w", err)
	}
	if changed {
		if err := s.saveLocked(out); err != nil {
			return fmt.Errorf("persist sanitized settings before credential removal: %w", err)
		}
		if deleteAfter != "" {
			if err := s.secrets.Delete(deleteAfter); err != nil {
				log.Printf("settings: could not delete migrated legacy LLM credential %q: %v", deleteAfter, err)
			}
		}
	}
	return s.deleteLLMAPIKeyLocked(out)
}

func (s *Service) llmAPIKeyStatusLocked() LLMAPIKeyStatus {
	out, _, _ := s.loadLocked()
	if s.loadErr != nil {
		return LLMAPIKeyStatus{State: "unavailable", Message: s.loadErr.Error()}
	}
	if store, ok := s.secrets.(unreadableStore); ok && store.CanResetUnreadable() {
		return LLMAPIKeyStatus{
			State: "unavailable", ResetAvailable: true,
			Message: "The saved credentials in secrets.json cannot be read. Restore access and restart Novera, or back up and reset the store.",
		}
	}
	ref := strings.TrimSpace(out.LLM.APIKeyRef)
	if ref == "" {
		return LLMAPIKeyStatus{State: "missing"}
	}
	if s.secrets == nil {
		return LLMAPIKeyStatus{State: "unavailable", Message: "Credential storage is unavailable."}
	}
	if ref == legacyLLMAPIKeyRef {
		_, found, err := secretStoreGetChecked(s.secrets, ref)
		if err != nil {
			return LLMAPIKeyStatus{State: "unavailable", Message: fmt.Sprintf("Credential storage is unavailable: %v", err)}
		}
		if found {
			return LLMAPIKeyStatus{
				State:   "quarantined",
				Message: "A legacy API key is quarantined and cannot be used. Re-enter it for this provider origin.",
			}
		}
		return LLMAPIKeyStatus{State: "missing"}
	}
	expected, err := llmCredentialRef(out.LLM)
	if err != nil || ref != expected {
		return LLMAPIKeyStatus{State: "missing"}
	}
	_, found, readErr := secretStoreGetChecked(s.secrets, expected)
	if readErr != nil {
		return LLMAPIKeyStatus{State: "unavailable", Message: fmt.Sprintf("Credential storage is unavailable: %v", readErr)}
	}
	if !found {
		return LLMAPIKeyStatus{State: "missing"}
	}
	return LLMAPIKeyStatus{State: "verified"}
}

// GetLLMAPIKeyStatus reports whether the current credential is verified,
// quarantined legacy evidence, absent, or temporarily unverifiable.
func (s *Service) GetLLMAPIKeyStatus() LLMAPIKeyStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.llmAPIKeyStatusLocked()
}

// HasLLMAPIKey is retained for compatibility and reports true only for a
// backend-verified current origin-bound key.
func (s *Service) HasLLMAPIKey() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.llmAPIKeyStatusLocked().State == "verified"
}
