//go:build windows

package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsShellUsesSystemCmdWithRawCommandLine(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("COMSPEC", filepath.Join(root, "cmd.exe"))
	const command = `cd "src dir" && echo "ok"`
	cmd, err := newShellCommand(root, command)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(system, "cmd.exe"); cmd.Path != want {
		t.Fatalf("shell path = %q, want %q", cmd.Path, want)
	}
	attr := cmd.SysProcAttr
	if attr == nil || !attr.HideWindow || attr.CmdLine != windowsCommandLine(command) {
		t.Fatalf("unexpected shell attributes: %+v", attr)
	}
}

func TestWindowsShellWaitsForJobOwnership(t *testing.T) {
	root := t.TempDir()
	cmd, err := newShellCommand(root, "echo owned>marker.txt")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_SUSPENDED == 0 {
		t.Fatal("shell must start suspended")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	path := filepath.Join(root, "marker.txt")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("shell ran before assignment")
	}
	tree, err := ownCommandTree(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.close()
	timer := time.AfterFunc(5*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestCommandOutputDecodesOEMAndPreservesUTF8(t *testing.T) {
	if got := decodeCodePage([]byte{0x8f, 0xe0, 0xa8, 0xa2, 0xa5, 0xe2}, 866); got != "Привет" {
		t.Fatalf("cp866 output %q", got)
	}
	if got := decodeCommandOutput([]byte("Привіт")); got != "Привіт" {
		t.Fatalf("UTF-8 output %q", got)
	}
}
