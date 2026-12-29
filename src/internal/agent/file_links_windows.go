//go:build windows

package agent

import (
	"os"

	"golang.org/x/sys/windows"
)

func singleFileLink(path string, _ os.FileInfo) bool {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(handle, &info)
	closeErr := windows.CloseHandle(handle)
	return err == nil && closeErr == nil && info.NumberOfLinks == 1 &&
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
