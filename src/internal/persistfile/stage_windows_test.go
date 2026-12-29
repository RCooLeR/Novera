package persistfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsStageDisposition(t *testing.T) {
	dir := t.TempDir()
	for _, keep := range []bool{false, true} {
		f, err := CreateStage(dir, ".stage-*.tmp")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := f.Chmod(0600); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("data"); err != nil {
			t.Fatal(err)
		}
		if err := f.Sync(); err != nil {
			t.Fatal(err)
		}
		if keep {
			if err := KeepStage(f); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if !keep {
			if _, err := os.Lstat(f.Name()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("abandoned stage: %v", err)
			}
			continue
		}
		final := filepath.Join(dir, "published")
		if err := Rename(f.Name(), final); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(final); err != nil || string(data) != "data" {
			t.Fatalf("published stage: %q, %v", data, err)
		}
	}
}

func TestWindowsRenameRetryLimits(t *testing.T) {
	for _, cause := range []error{windows.ERROR_SHARING_VIOLATION, windows.ERROR_ACCESS_DENIED, windows.ERROR_FILE_NOT_FOUND} {
		attempts := 0
		var delay time.Duration
		err := retryRename(func() error { attempts++; return &os.LinkError{Err: cause} }, func(d time.Duration) { delay += d })
		want := 6
		if cause == windows.ERROR_FILE_NOT_FOUND {
			want = 1
		}
		if !errors.Is(err, cause) || attempts != want || delay > time.Second {
			t.Fatalf("attempts=%d delay=%v err=%v", attempts, delay, err)
		}
	}
}
