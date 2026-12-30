//go:build windows

package bigfile

import "golang.org/x/sys/windows"

func publishServiceOutput(oldPath, newPath string, replace bool) error {
	if replace {
		return windows.Rename(oldPath, newPath)
	}
	from, err := windows.UTF16PtrFromString(oldPath)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(newPath)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}
