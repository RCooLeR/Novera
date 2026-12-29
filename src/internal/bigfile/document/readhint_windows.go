//go:build windows

package document

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// regularfile.Open already requests FILE_FLAG_SEQUENTIAL_SCAN on Windows.
func applyReadHint(f *os.File, _ string) *os.File { return f }

// File indexes can repeat on remote volumes. Require a matching resolved
// path unless the descriptor confirms a local hard link.
func sourceAlias(f *os.File) (string, bool) {
	path := filepath.Clean(f.Name())
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if strings.Contains(path[len(filepath.VolumeName(path)):], ":") || remoteVolume(path) {
		return path, false
	}
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info)
	return path, err == nil && info.NumberOfLinks > 1
}
