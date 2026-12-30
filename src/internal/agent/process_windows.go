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

	"novera/internal/winprocess"
)

func newShellCommand(root, command string) (*exec.Cmd, error) {
	if err := checkCommandDirectory(root); err != nil {
		return nil, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	// Avoid PATH lookup and os/exec's argv quoting, which cmd.exe does not parse.
	cmd := exec.Command(filepath.Join(system, "cmd.exe"))
	cmd.Dir = root
	// A bare tool name should use PATH. Running a workspace script requires
	// an explicit path in the reviewed command.
	cmd.Env = append(cmd.Environ(), "NoDefaultCurrentDirectoryInExePath=1")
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
	if err := winprocess.ResumePrimaryThread(uint32(cmd.Process.Pid)); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	return &commandTree{job: job}, nil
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
