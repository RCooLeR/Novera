//go:build windows

package document

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func deferIndexForSource(file *os.File) bool {
	path, err := filepath.Abs(file.Name())
	if err != nil || remoteVolume(path) {
		return true
	}
	// Check the final target too, since a local link can reach a share.
	final, err := filepath.EvalSymlinks(path)
	return err != nil || remoteVolume(final)
}

func remoteVolume(path string) bool {
	volume := filepath.VolumeName(path)
	if volume == "" || strings.HasPrefix(volume, `\\`) {
		return true
	}
	root, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return true
	}
	switch windows.GetDriveType(root) {
	case windows.DRIVE_REMOTE, windows.DRIVE_UNKNOWN, windows.DRIVE_NO_ROOT_DIR:
		return true
	}
	return false
}
