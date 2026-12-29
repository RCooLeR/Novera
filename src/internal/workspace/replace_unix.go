//go:build !windows

package workspace

import (
	"errors"
	"os"
	"syscall"
)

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
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink > 1 {
		return errors.New("saving would break hard links. Save a separate copy")
	}
	if info.Mode().Perm()&0o222 == 0 {
		return errors.New("the file is read-only. Make it writable or save a separate copy")
	}
	return tmp.Chmod(info.Mode().Perm())
}

func replaceExisting(tmp, dest string) error {
	return os.Rename(tmp, dest)
}
