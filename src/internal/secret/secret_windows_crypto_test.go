//go:build windows

package secret

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDPAPIDecryptErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		code       syscall.Errno
		unreadable bool
	}{
		{"invalid data", windows.ERROR_INVALID_DATA, true},
		{"invalid data HRESULT", 0x8007000d, true},
		{"unavailable user key", 0x8009000b, true},
		{"access denied", windows.ERROR_ACCESS_DENIED, false},
		{"busy", windows.ERROR_BUSY, false},
		{"unknown key error", 0x80090020, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, err := range []error{tc.code, fmt.Errorf("native call: %w", tc.code)} {
				got := classifyDPAPIDecryptError(err)
				if errors.Is(got, ErrCiphertextAuthentication) != tc.unreadable {
					t.Fatalf("unreadable = %v, want %v", errors.Is(got, ErrCiphertextAuthentication), tc.unreadable)
				}
				if !errors.Is(got, tc.code) {
					t.Fatal("native cause was lost")
				}
			}
		})
	}
	if classifyDPAPIDecryptError(nil) != nil {
		t.Fatal("successful decrypt became an error")
	}
}

func TestDPAPIUnavailableKeyRecoveryPreservesBytesAndRechecks(t *testing.T) {
	for _, code := range []syscall.Errno{windows.ERROR_INVALID_DATA, 0x8007000d, 0x8009000b} {
		t.Run(fmt.Sprintf("%x", uint32(code)), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "secrets.json")
			original := []byte(`{"fixture":"` + strings.Repeat("QUJD", 64) + `"}`)
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			store := &Store{path: path}
			store.load()
			var native error = fmt.Errorf("DPAPI: %w", code)
			store.hooks.decryptSession = func(bool) (ciphertextDecryptor, error) {
				return func(ciphertextRecord, string) (string, error) {
					return "", classifyDPAPIDecryptError(native)
				}, nil
			}
			native = windows.ERROR_ACCESS_DENIED
			if store.CanResetUnreadable() || store.healthErr != nil {
				t.Fatal("temporary backend failure offered recovery or latched corruption")
			}
			native = nil
			if err := store.Health(); err != nil {
				t.Fatal("temporary backend failure did not recover on retry")
			}
			native = code
			if !store.CanResetUnreadable() {
				t.Fatal("unavailable key must offer explicit recovery")
			}
			if err := store.Set("new.ref", "synthetic"); err == nil {
				t.Fatal("ordinary write reset unreadable store")
			}
			for _, failure := range []error{nil, windows.ERROR_ACCESS_DENIED} {
				native = failure
				if _, err := store.ResetUnreadable(); err == nil {
					t.Fatal("readable or transient store was reset")
				}
				current, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(current, original) {
					t.Fatal("rejected recovery changed source bytes")
				}
			}
			native = code
			if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.ResetUnreadable(); err == nil {
				t.Fatal("changed store was reset")
			}
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			backup, err := store.ResetUnreadable()
			if err != nil {
				t.Fatal(err)
			}
			saved, err := os.ReadFile(filepath.Join(dir, backup, "secrets.json"))
			if err != nil || !bytes.Equal(saved, original) {
				t.Fatal("backup changed source bytes")
			}
			store.hooks.decryptSession = nil
			if err := store.Set("new.ref", "synthetic"); err != nil {
				t.Fatal(err)
			}
			if got, ok, err := store.GetChecked("new.ref"); err != nil || !ok || got != "synthetic" {
				t.Fatal("reset store cannot save and read new credentials")
			}
		})
	}
}

func TestDPAPIV2RoundTripBindsCiphertextToRef(t *testing.T) {
	encoded, err := encryptString("platform secret", "owned.ref", false)
	if err != nil {
		t.Skipf("DPAPI encryption unavailable for current test identity: %v", err)
	}
	record, err := decodeCiphertextRecord(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if record.format != ciphertextV2 {
		t.Fatalf("format = %v, want v2", record.format)
	}
	decrypt, err := newCiphertextDecryptor(true)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := decrypt(record, "owned.ref")
	if err != nil || plain != "platform secret" {
		t.Fatalf("round trip = (%q, %v)", plain, err)
	}
	if _, err := decrypt(record, "swapped.ref"); !errors.Is(err, ErrCiphertextAuthentication) {
		t.Fatalf("wrong-ref decrypt error = %v, want ErrCiphertextAuthentication", err)
	}
}
