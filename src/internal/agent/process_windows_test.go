//go:build windows

package agent

import (
	"os"
	"path/filepath"
	"strings"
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

func TestWindowsShellRejectsUnsupportedWorkingDirectories(t *testing.T) {
	for _, root := range []string{
		`\\server\share\project`, `//server/share/project`, `\\wsl.localhost\Ubuntu\home`,
		`\\?\UNC\server\share\project`, `\\.\UNC\server\share\project`, `D:relative`, `\rooted`,
	} {
		if cmd, err := newShellCommand(root, "cd"); err == nil || cmd != nil {
			t.Errorf("prepared shell for %q", root)
		}
	}
	if err := checkCommandDirectory(`D:\Project Files\example`); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsShellResolvesBareToolFromPath(t *testing.T) {
	s := commandTestService(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("PATHEXT", ".CMD")
	for dir, label := range map[string]string{bin: "from-path", s.ws.Root(): "from-workspace"} {
		if err := os.WriteFile(filepath.Join(dir, "novera-tool.cmd"), []byte("@echo "+label+"\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const variable = "NoDefaultCurrentDirectoryInExePath"
	before, present := os.LookupEnv(variable)
	for command, want := range map[string]string{"novera-tool": "from-path", `.\novera-tool.cmd`: "from-workspace"} {
		output, err := s.runCommand(t.Context(), command, 10*time.Second)
		if err != nil || strings.TrimSpace(output) != want {
			t.Fatalf("%q output = %q, error = %v, want %q", command, output, err, want)
		}
	}
	if after, ok := os.LookupEnv(variable); ok != present || after != before {
		t.Fatal("shell changed the parent environment")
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
