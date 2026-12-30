//go:build windows

// Package winprocess coordinates suspended process startup on Windows.
package winprocess

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ResumePrimaryThread resumes a process after job assignment.
// os/exec releases the primary thread handle immediately. A newly created
// suspended process must have exactly one thread. Keep it suspended until its
// descendants will inherit our job, or fail closed and let the caller reap it.
func ResumePrimaryThread(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var id uint32
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		if id != 0 {
			return errors.New("expected a single suspended process thread")
		}
		id = entry.ThreadID
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return err
	}
	if id == 0 {
		return errors.New("suspended process thread not found")
	}
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME|windows.THREAD_QUERY_LIMITED_INFORMATION, false, id)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(thread)
	// A thread ID may be recycled between the snapshot and OpenThread.
	owner, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessIdOfThread").Call(uintptr(thread))
	if uint32(owner) != pid {
		return errors.New("process thread ownership changed")
	}
	count, err := windows.ResumeThread(thread)
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("unexpected process suspend count")
	}
	return nil
}
