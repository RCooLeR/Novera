//go:build windows

package agent

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

func newShellCommand(root, command string) (*exec.Cmd, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	// Avoid PATH lookup and os/exec's argv quoting, which cmd.exe does not parse.
	cmd := exec.Command(filepath.Join(system, "cmd.exe"))
	cmd.Dir = root
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_SUSPENDED,
		CmdLine:       windowsCommandLine(command),
	}
	return cmd, nil
}

type commandTree struct {
	job windows.Handle
}

func ownCommandTree(cmd *exec.Cmd) (*commandTree, error) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil, errors.New("command process did not start")
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	err = windows.AssignProcessToJobObject(job, process)
	windows.CloseHandle(process)
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	if err := resumeOwnedShell(uint32(cmd.Process.Pid)); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	return &commandTree{job: job}, nil
}

// os/exec releases the primary thread handle immediately. A newly created
// suspended shell must have exactly one thread. Keep it suspended until its
// descendants will inherit our job, or fail closed and let the caller reap it.
func resumeOwnedShell(pid uint32) error {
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
			return errors.New("expected a single suspended shell thread")
		}
		id = entry.ThreadID
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return err
	}
	if id == 0 {
		return errors.New("suspended shell thread not found")
	}
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME|windows.THREAD_QUERY_LIMITED_INFORMATION, false, id)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(thread)
	// A thread ID may be recycled between the snapshot and OpenThread.
	owner, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessIdOfThread").Call(uintptr(thread))
	if uint32(owner) != pid {
		return errors.New("shell thread ownership changed")
	}
	count, err := windows.ResumeThread(thread)
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("unexpected shell suspend count")
	}
	return nil
}

func (tree *commandTree) kill() error {
	if tree == nil || tree.job == 0 {
		return nil
	}
	return windows.TerminateJobObject(tree.job, 1)
}

func (tree *commandTree) close() error {
	if tree == nil || tree.job == 0 {
		return nil
	}
	err := windows.CloseHandle(tree.job)
	tree.job = 0
	return err
}

// cmd.exe's built-ins use the system OEM code page for redirected output.
// Modern tools usually write UTF-8, which takes precedence whenever valid.
func decodeCommandOutput(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	const cpOEM = 1
	return decodeCodePage(data, cpOEM)
}

func decodeCodePage(data []byte, codePage uint32) string {
	if len(data) == 0 {
		return ""
	}
	buf := make([]uint16, len(data))
	n, err := windows.MultiByteToWideChar(codePage, 0, &data[0], int32(len(data)), &buf[0], int32(len(buf)))
	if err != nil {
		return strings.ToValidUTF8(string(data), "\uFFFD")
	}
	return string(utf16.Decode(buf[:n]))
}
