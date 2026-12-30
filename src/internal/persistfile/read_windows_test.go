//go:build windows

package persistfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestReadWaitsForWindowsSharingLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readOnce(path, 32); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		_ = windows.CloseHandle(h)
		t.Fatalf("fixture did not lock the file: %v", err)
	}
	released := make(chan error, 1)
	time.AfterFunc(60*time.Millisecond, func() { released <- windows.CloseHandle(h) })
	got, err := Read(path, 32)
	if releaseErr := <-released; releaseErr != nil {
		t.Fatal(releaseErr)
	}
	if err != nil || string(got) != "{}" {
		t.Fatalf("read after release: %q, %v", got, err)
	}
}
