package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type unavailableCredentials struct {
	fakeSecretStore
	backups int
}

func (f *unavailableCredentials) CanResetUnreadable() bool { return f.healthErr != nil }

func (f *unavailableCredentials) ResetUnreadable() (string, error) {
	f.backups++
	f.healthErr = nil
	f.values = map[string]string{}
	return "fixture-backup", nil
}

func TestResetUnreadableCredentialsDetachesOnlyAfterBackup(t *testing.T) {
	store := &unavailableCredentials{}
	s := &Service{path: filepath.Join(t.TempDir(), "settings.json"), secrets: store}
	initial := defaults()
	ref, err := llmCredentialRef(initial.LLM)
	if err != nil {
		t.Fatal(err)
	}
	initial.LLM.APIKeyRef = ref
	if err := s.saveLocked(initial); err != nil {
		t.Fatal(err)
	}
	store.healthErr = errors.New("unreadable fixture")
	status := s.GetLLMAPIKeyStatus()
	if status.State != "unavailable" || !status.ResetAvailable || s.Load().LLM.APIKeyRef != ref {
		t.Fatal("checking recovery must preserve the reference")
	}
	name, err := s.ResetUnreadableCredentials()
	if err != nil || name != "fixture-backup" || store.backups != 1 || store.deleteCalls != 0 {
		t.Fatalf("recovery did not preserve the original file: %v", err)
	}
	reloaded := s.Load()
	if reloaded.LLM.APIKeyRef != "" || reloaded.LLM.BaseURL != initial.LLM.BaseURL {
		t.Fatal("recovery must detach the unreadable key and preserve the destination")
	}
	if _, err := s.ResetUnreadableCredentials(); err == nil {
		t.Fatal("a second reset must fail")
	}
	if err := os.WriteFile(s.path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	store.healthErr = errors.New("unreadable fixture")
	if _, err := s.ResetUnreadableCredentials(); err == nil || store.backups != 1 {
		t.Fatal("unreadable settings permitted a credential reset")
	}
}
