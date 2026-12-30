package fileio

import (
	"golang.org/x/sys/windows"

	"novera/internal/persistfile"
)

// The temporary file is a sibling of the destination. MoveFileEx without
// REPLACE_EXISTING or COPY_ALLOWED also works on volumes without hard links.
func (o *AtomicOutput) publishExclusive() error {
	from, err := windows.UTF16PtrFromString(o.tempPath)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(o.finalPath)
	if err != nil {
		return err
	}
	if err := persistfile.KeepStage(o.file); err != nil {
		return err
	}
	err = o.file.Close()
	o.file = nil
	if err != nil {
		return err
	}
	if err := persistfile.RetryFileOperation(func() error {
		if err := o.verifyOwnedTemp(); err != nil {
			return err
		}
		return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
	}); err != nil {
		return err
	}
	o.tempPath = ""
	return nil
}
