package settings

import (
	"errors"
	"fmt"
)

type unreadableStore interface {
	CanResetUnreadable() bool
	ResetUnreadable() (string, error)
}

// ResetUnreadableCredentials preserves all encrypted records in a private
// sibling directory. A settings read failure must never authorize recovery.
func (s *Service) ResetUnreadableCredentials() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, _, _ := s.loadLocked()
	if s.loadErr != nil {
		return "", s.loadErr
	}
	store, ok := s.secrets.(unreadableStore)
	if !ok || !store.CanResetUnreadable() {
		return "", errors.New("the credential store is not eligible for recovery")
	}
	name, err := store.ResetUnreadable()
	if err != nil {
		return "", err
	}
	if current.LLM.APIKeyRef != "" {
		current.LLM.APIKeyRef = ""
		if err := s.saveLocked(current); err != nil {
			return "", fmt.Errorf("credentials backed up in %s, but settings could not be updated: %w", name, err)
		}
	}
	return name, nil
}
