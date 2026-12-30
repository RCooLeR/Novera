//go:build windows

package artifacts

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func canonicalRegistryRoot(path string) (string, error) {
	// Workspace.Open already canonicalizes Windows roots. Avoid EvalSymlinks
	// here because opening ordinary private directories can be denied under
	// race-instrumented processes even when no reparse point is present.
	return filepath.Clean(path), nil
}

// Read reparse metadata without following the entry. Only Cloud Files tags are
// accepted as ordinary sync metadata; links and unknown tags stay fail-closed.
func registryPathLinkStatus(path string) (resolved string, linked bool, err error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false, err
	}
	attributes, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return "", false, err
	}
	if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return path, false, nil
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(ptr, &data)
	if err != nil {
		return "", false, err
	}
	defer windows.FindClose(handle)
	return path, !cloudRegistryTag(data.Reserved0), nil
}

func registryRegularMode(mode os.FileMode) bool {
	return (mode &^ os.ModeIrregular).IsRegular()
}

func registryOpenedRegular(file *os.File, info os.FileInfo) bool {
	if !registryRegularMode(info.Mode()) {
		return false
	}
	var tag struct {
		attributes uint32
		reparseTag uint32
	}
	if err := windows.GetFileInformationByHandleEx(windows.Handle(file.Fd()), windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
		return false
	}
	if tag.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return cloudRegistryFileMode(info.Mode(), tag.reparseTag)
	}
	return info.Mode().IsRegular()
}
