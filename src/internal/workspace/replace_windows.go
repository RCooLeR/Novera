//go:build windows

package workspace

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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
	backup := filepath.Join(filepath.Dir(dest), ".novera-"+rand.Text()+".bak")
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
	for attempt := 0; ; attempt++ {
		ok, _, cause := replaceFileW.Call(uintptr(unsafe.Pointer(original)), uintptr(unsafe.Pointer(replacement)), uintptr(unsafe.Pointer(recovery)), 0, 0, 0)
		if ok != 0 {
			if err := os.Remove(backup); err != nil {
				return fmt.Errorf("file saved but the original backup remains at %q: %w", backup, err)
			}
			return nil
		}
		if _, err := os.Lstat(backup); err == nil {
			return fmt.Errorf("save failed. The original is available at %q: %w", backup, cause)
		}
		if attempt >= 3 || !errors.Is(cause, windows.ERROR_SHARING_VIOLATION) {
			return fmt.Errorf("cannot replace the file while preserving metadata: %w", cause)
		}
		time.Sleep((25 * time.Millisecond) << attempt)
	}
}
