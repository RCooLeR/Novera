//go:build windows

package bigfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsOutputRetryRechecksDestination(t *testing.T) {
	source, doc := openOutputTestDocument(t, "source-data")
	destination := filepath.Join(filepath.Dir(source), "output.txt")
	output, err := newStagedServiceOutput(doc, source, destination)
	if err != nil {
		t.Fatal(err)
	}
	defer output.abort()
	if _, err := output.Write([]byte("complete output")); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	output.publish = func(_, target string, replace bool) error {
		attempts++
		if replace {
			t.Fatal("absent approved target selected replace semantics")
		}
		if err := os.WriteFile(target, []byte("intervening writer"), 0o600); err != nil {
			t.Fatal(err)
		}
		return windows.ERROR_SHARING_VIOLATION
	}
	if err := output.commit(t.Context(), nil); !errors.Is(err, ErrOutputDestinationChanged) {
		t.Fatalf("retry conflict = %v", err)
	}
	if attempts != 1 {
		t.Fatalf("retried mutation after destination changed: %d attempts", attempts)
	}
	got, err := os.ReadFile(destination)
	if err != nil || string(got) != "intervening writer" {
		t.Fatal("retry overwrote intervening writer")
	}
}
