//go:build !windows

package gitsvc

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func hideWindow(_ *exec.Cmd) {}

func prepareGitProcessTree(cmd *exec.Cmd) (attach func() error, release func(), err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return func() error { return nil }, func() {}, nil
}
