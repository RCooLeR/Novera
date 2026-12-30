//go:build windows

package workspace

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"novera/internal/persistfile"
)

var replaceFileW = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

// Stage under the original DACL before writing any content. A normal temp
// file inherits folder permissions, which can be more permissive.
func prepareReplacement(tmp *os.File, dest string) error {
	info, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrRawNotRegular
	}
	f, err := os.Open(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	var attrs windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &attrs); err != nil {
		return err
	}
	if attrs.NumberOfLinks > 1 {
		return errors.New("saving would break hard links. Save a separate copy")
	}
	if attrs.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		return errors.New("the file is read-only. Make it writable or save a separate copy")
	}
	if attrs.FileAttributes&windows.FILE_ATTRIBUTE_ENCRYPTED != 0 {
		return errors.New("cannot safely stage an encrypted file. Save a separate copy in an encrypted folder")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("cannot read file permissions: %w", err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("cannot read file access list: %w", err)
	}
	security := windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	if err := windows.SetNamedSecurityInfo(tmp.Name(), windows.SE_FILE_OBJECT, windows.SECURITY_INFORMATION(security), nil, nil, acl, nil); err != nil {
		return fmt.Errorf("cannot preserve file permissions: %w", err)
	}
	name, err := windows.UTF16PtrFromString(tmp.Name())
	if err != nil {
		return err
	}
	const copyFlags = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED
	return windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_ARCHIVE|attrs.FileAttributes&copyFlags)
}

// ReplaceFileW merges the original streams and security information. Supply
// a unique backup name so a failed move cannot orphan the original file.
func replaceExisting(tmp, dest string) error {
	return replaceExistingWithOps(tmp, dest, replacementOps{
		replace: nativeReplaceFile, remove: os.Remove, restore: renameNoReplace,
		retry: persistfile.RetryFileOperation,
	})
}

type replacementOps struct {
	replace func(string, string, string) error
	remove  func(string) error
	restore func(string, string) error
	retry   func(func() error) error
}

func replaceExistingWithOps(tmp, dest string, ops replacementOps) error {
	backup := filepath.Join(filepath.Dir(dest), ".novera-"+rand.Text()+".bak")
	original, err := os.Lstat(dest)
	if err != nil {
		return err
	}
	staged, err := os.Lstat(tmp)
	if err != nil {
		return err
	}
	if !original.Mode().IsRegular() || !staged.Mode().IsRegular() {
		return ErrRawNotRegular
	}
	expectedRevision := revisionOfFile(dest)
	finish := func() error {
		if err := ops.retry(func() error {
			info, err := os.Lstat(backup)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !os.SameFile(original, info) {
				return ErrStale
			}
			return ops.remove(backup)
		}); err != nil {
			return &savedWithBackupWarning{path: backup}
		}
		return nil
	}
	return ops.retry(func() error {
		current, err := os.Lstat(dest)
		if err != nil || !os.SameFile(original, current) || current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) || revisionOfFile(dest) != expectedRevision {
			return ErrStale
		}
		currentStage, err := os.Lstat(tmp)
		if err != nil || !os.SameFile(staged, currentStage) || currentStage.Size() != staged.Size() || !currentStage.ModTime().Equal(staged.ModTime()) {
			return ErrStale
		}
		cause := ops.replace(tmp, dest, backup)
		if cause == nil {
			return finish()
		}
		// ReplaceFileW can move either name before reporting an error. Determine
		// the result by pinned identities, never by the error code alone.
		after, destinationErr := os.Lstat(dest)
		if destinationErr == nil && os.SameFile(staged, after) {
			return finish()
		}
		recovered, backupErr := os.Lstat(backup)
		if backupErr == nil {
			if !os.SameFile(original, recovered) {
				return fmt.Errorf("replacement failed and its backup identity changed; inspect %q", backup)
			}
			if errors.Is(destinationErr, os.ErrNotExist) {
				restoreErr := ops.retry(func() error {
					info, err := os.Lstat(backup)
					if err != nil || !os.SameFile(original, info) || revisionOfFile(backup) != expectedRevision {
						return ErrStale
					}
					if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
						return ErrStale
					}
					return ops.restore(backup, dest)
				})
				if restoreErr == nil {
					return fmt.Errorf("save failed; the original file was restored: %v", cause)
				}
				return fmt.Errorf("save failed; the original remains at %q because restoration failed: %v (replacement: %v)", backup, restoreErr, cause)
			}
			return fmt.Errorf("save failed; the destination changed and the original remains at %q: %v", backup, cause)
		}
		if !errors.Is(backupErr, os.ErrNotExist) {
			return fmt.Errorf("cannot inspect replacement backup %q: %v", backup, backupErr)
		}
		return fmt.Errorf("cannot replace the file while preserving metadata: %w", cause)
	})
}

func nativeReplaceFile(tmp, dest, backup string) error {
	original, err := windows.UTF16PtrFromString(dest)
	if err != nil {
		return err
	}
	replacement, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	recovery, err := windows.UTF16PtrFromString(backup)
	if err != nil {
		return err
	}
	ok, _, cause := replaceFileW.Call(uintptr(unsafe.Pointer(original)), uintptr(unsafe.Pointer(replacement)), uintptr(unsafe.Pointer(recovery)), 0, 0, 0)
	if ok != 0 {
		return nil
	}
	return cause
}
