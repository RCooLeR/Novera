package settings

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsRetryKeepsNewerDataAndBlocksFallbackProvider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"formatVersion":42,"futurePreference":true}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Service{path: path}
	var enabled bool
	WireIndexCache(s, func(value bool) { enabled = value })
	if _, err := LoadForProvider(s); err == nil || !strings.Contains(err.Error(), "version 42") || enabled {
		t.Fatal("unexpected provider or cache fallback")
	}
	if s.RetryLoad() == nil || s.Save(defaults()) == nil {
		t.Fatal("failed retry unlocked the current document")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("future settings changed: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"theme":"light"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryLoad(); err != nil {
		t.Fatal(err)
	}
	current, err := LoadForProvider(s)
	if err != nil || current.Theme != "light" || !enabled {
		t.Fatalf("valid legacy settings not recovered: %v", err)
	}
	current.DisableIndexCache = true
	if err := s.Save(current); err != nil {
		t.Fatal(err)
	}
	reopened := (&Service{path: path}).Load()
	if enabled || !reopened.DisableIndexCache || reopened.FormatVersion != settingsFormatVersion {
		t.Fatal("disabled cache preference not applied and persisted")
	}
}
