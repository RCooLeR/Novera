//go:build windows

package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func fastReplacementRetry(operation func() error) error {
	for range 3 {
		err := operation()
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return err
		}
	}
	return windows.ERROR_SHARING_VIOLATION
}

func TestWindowsCommittedSaveWarningKeepsRevisionAcknowledgement(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "saved.txt")
	if err := os.WriteFile(path, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openTransformTestWorkspace(t, root)
	tracker := &replacementWriteTracker{}
	WireSelfWriteNotifier(s, tracker)
	var backup, warning string
	var replaceCalls int
	err := s.writeAtomic(path, []byte("after"), func(tmp, dest string) error {
		return replaceExistingWithOps(tmp, dest, replacementOps{
			replace: func(tmp, dest, saved string) error {
				replaceCalls++
				backup = saved
				if err := os.Rename(dest, saved); err != nil {
					return err
				}
				return os.Rename(tmp, dest)
			},
			remove:  func(string) error { return windows.ERROR_ACCESS_DENIED },
			restore: renameNoReplace, retry: fastReplacementRetry,
		})
	}, func(message string) { warning = message })
	if err != nil || warning == "" || replaceCalls != 1 {
		t.Fatalf("committed save: warning=%q calls=%d error=%v", warning, replaceCalls, err)
	}
	if tracker.revision != revisionOfBytes([]byte("after")) {
		t.Fatal("watcher did not acknowledge committed bytes")
	}
	assertTransformFileContent(t, path, "after")
	assertTransformFileContent(t, backup, "before")
}

type replacementWriteTracker struct{ revision string }

func (*replacementWriteTracker) Suppress(string)                         {}
func (t *replacementWriteTracker) FinishWrite(_ string, revision string) { t.revision = revision }

func TestWindowsPartialReplacementRestoresOriginalWithoutClobber(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprintf("conflict_%v", conflict), func(t *testing.T) {
			dir := t.TempDir()
			dest, staged := filepath.Join(dir, "original.txt"), filepath.Join(dir, "stage.txt")
			if err := os.WriteFile(dest, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(staged, []byte("edited"), 0o600); err != nil {
				t.Fatal(err)
			}
			var backup string
			err := replaceExistingWithOps(staged, dest, replacementOps{
				replace: func(_, dest, saved string) error {
					backup = saved
					if err := os.Rename(dest, saved); err != nil {
						return err
					}
					return windows.ERROR_UNABLE_TO_MOVE_REPLACEMENT
				},
				remove: os.Remove,
				restore: func(from, to string) error {
					if conflict {
						if err := os.WriteFile(to, []byte("intervening"), 0o600); err != nil {
							return err
						}
					}
					return renameNoReplace(from, to)
				}, retry: fastReplacementRetry,
			})
			if err == nil {
				t.Fatal("failed replacement reported success")
			}
			if conflict {
				assertTransformFileContent(t, dest, "intervening")
				assertTransformFileContent(t, backup, "original")
			} else {
				assertTransformFileContent(t, dest, "original")
			}
			assertTransformFileContent(t, staged, "edited")
		})
	}
}

func TestWindowsReplacementRetryRechecksOriginal(t *testing.T) {
	dir := t.TempDir()
	dest, staged := filepath.Join(dir, "original.txt"), filepath.Join(dir, "stage.txt")
	if err := os.WriteFile(dest, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	err := replaceExistingWithOps(staged, dest, replacementOps{
		replace: func(_, dest, _ string) error {
			attempts++
			if err := os.WriteFile(dest, []byte("intervening"), 0o600); err != nil {
				return err
			}
			return windows.ERROR_SHARING_VIOLATION
		}, remove: os.Remove, restore: renameNoReplace, retry: fastReplacementRetry,
	})
	if !errors.Is(err, ErrStale) || attempts != 1 {
		t.Fatalf("retry = %v, attempts=%d", err, attempts)
	}
	assertTransformFileContent(t, dest, "intervening")
}

func TestWindowsReplacementRecognizesCommittedNativeFailure(t *testing.T) {
	dir := t.TempDir()
	dest, staged := filepath.Join(dir, "original.txt"), filepath.Join(dir, "stage.txt")
	if err := os.WriteFile(dest, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := replaceExistingWithOps(staged, dest, replacementOps{
		replace: func(tmp, dest, saved string) error {
			if err := os.Rename(dest, saved); err != nil {
				return err
			}
			if err := os.Rename(tmp, dest); err != nil {
				return err
			}
			return windows.ERROR_UNABLE_TO_MOVE_REPLACEMENT
		}, remove: os.Remove, restore: renameNoReplace, retry: fastReplacementRetry,
	})
	if err != nil {
		t.Fatal("committed bytes were reported as an unsuccessful save:", err)
	}
	assertTransformFileContent(t, dest, "edited")
}

func TestWindowsSavePreservesAttributesAndNamedStreams(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	path := filepath.Join(root, "hidden.txt")
	if err := os.WriteFile(path, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	stream := path + ":metadata"
	if err := os.WriteFile(stream, []byte("original metadata"), 0o600); err != nil {
		t.Skipf("volume does not support named streams: %v", err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	const flags = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED
	if err := windows.SetFileAttributes(name, flags); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteFile("hidden.txt", "after", revisionOfFile(path), "utf-8"); err != nil {
		t.Fatal(err)
	}
	assertTransformFileContent(t, path, "after")
	assertTransformFileContent(t, stream, "original metadata")
	attributes, err := windows.GetFileAttributes(name)
	if err != nil || attributes&flags != flags {
		t.Fatalf("attributes = %x, %v", attributes, err)
	}
}

func TestWindowsSaveRefusesReadOnly(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	path := filepath.Join(root, "locked.txt")
	if err := os.WriteFile(path, []byte("before"), 0o400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0o600)
	if _, err := s.WriteFile("locked.txt", "after", revisionOfFile(path), "utf-8"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("read-only error = %v", err)
	}
	assertTransformFileContent(t, path, "before")
}
