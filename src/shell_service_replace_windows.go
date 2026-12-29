//go:build windows

package main

import "golang.org/x/sys/windows"

func publishNewExport(oldPath, newPath string) error {
	source, err := windows.UTF16PtrFromString(oldPath)
	if err != nil {
		return err
	}
	dest, err := windows.UTF16PtrFromString(newPath)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(source, dest, windows.MOVEFILE_WRITE_THROUGH)
}

// Windows does not provide the same portable directory-fsync contract as Unix.
func syncExportDirectory(_, _ string) error { return nil }
