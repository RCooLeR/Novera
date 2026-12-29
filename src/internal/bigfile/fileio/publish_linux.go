package fileio

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func (o *AtomicOutput) publishExclusive() error {
	if err := o.verifyOwnedTemp(); err != nil {
		return err
	}
	err := unix.Renameat2(unix.AT_FDCWD, o.tempPath, unix.AT_FDCWD, o.finalPath, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EOPNOTSUPP) {
		return os.Link(o.tempPath, o.finalPath)
	}
	if err == nil {
		o.tempPath = ""
	}
	return err
}
