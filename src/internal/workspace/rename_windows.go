//go:build windows

package workspace

import (
	"os"

	"golang.org/x/sys/windows"
)

func renameNoReplace(oldPath, newPath string) error {
	from, err := windows.UTF16PtrFromString(oldPath)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(newPath)
	if err != nil {
		return err
	}
	// Leave MOVEFILE_REPLACE_EXISTING unset. Windows checks the destination
	// using the directory's own case-sensitivity rules during the move.
	if err := windows.MoveFileEx(from, to, 0); err != nil {
		return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: err}
	}
	return nil
}
