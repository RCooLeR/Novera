package persistfile

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// CreateStage arms deletion only on a new, exclusively held file. The kernel
// closes this handle on process exit. FILE_FLAG_DELETE_ON_CLOSE cannot be
// cancelled reliably, so use a reversible disposition instead.
func CreateStage(dir, pattern string) (*os.File, error) {
	if filepath.Base(pattern) != pattern || !strings.Contains(pattern, "*") {
		return nil, os.ErrInvalid
	}
	name := filepath.Join(dir, strings.Replace(pattern, "*", rand.Text(), 1))
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE,
		0, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create stage", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(h), name)
	if err := setDeleteDisposition(f, 1); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func setDeleteDisposition(f *os.File, remove byte) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var dispositionErr error
	err = raw.Control(func(fd uintptr) {
		dispositionErr = windows.SetFileInformationByHandle(windows.Handle(fd), windows.FileDispositionInfo, &remove, 1)
	})
	if err != nil {
		return err
	}
	if dispositionErr != nil {
		return &os.PathError{Op: "set stage cleanup", Path: f.Name(), Err: dispositionErr}
	}
	return nil
}

// KeepStage must succeed before close and publication. Never rename a file
// while its delete disposition is active.
func KeepStage(f *os.File) error { return setDeleteDisposition(f, 0) }

// Rename retries only transient Windows sharing and access failures.
func Rename(from, to string) error {
	var info os.FileInfo
	return retryRename(func() error {
		f, err := os.Open(from)
		if err != nil {
			return err
		}
		current, err := f.Stat()
		_ = f.Close()
		if err != nil {
			return err
		}
		if info == nil {
			info = current
		}
		link, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if !link.Mode().IsRegular() || !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
			return ErrUnsafePath
		}
		return os.Rename(from, to)
	}, time.Sleep)
}

func retryRename(rename func() error, wait func(time.Duration)) error {
	for attempt := 0; ; attempt++ {
		err := rename()
		if attempt >= 5 || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
			return err
		}
		wait((30 * time.Millisecond) << attempt)
	}
}

// RetryFileOperation retries only transient Windows sharing/access failures.
// The operation must recheck every relevant identity before each mutation.
func RetryFileOperation(operation func() error) error {
	return retryRename(operation, time.Sleep)
}
