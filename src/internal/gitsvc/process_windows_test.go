//go:build windows

package gitsvc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Simulate the Git for Windows launcher and its long-lived child without a
// real repository, user configuration or a running external command.
func TestWindowsGitReadOwnsChild(t *testing.T) {
	const key = "NOVERA_TEST_GIT_CHILD"
	switch os.Getenv(key) {
	case "child":
		time.Sleep(10 * time.Second)
		return
	case "launcher":
		child := exec.Command(os.Args[0], "-test.run=^TestWindowsGitReadOwnsChild$")
		child.Env = append(os.Environ(), key+"=child")
		hideWindow(child)
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("child.pid", []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = child.Wait()
		return
	}
	svc := testGitService(t)
	t.Setenv(key, "launcher")
	svc.command = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsGitReadOwnsChild$")
	}
	_, err := svc.git(2*time.Second, "rev-parse", "HEAD")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("read timeout: %v", err)
	}
	id, err := os.ReadFile(filepath.Join(svc.ws.Root(), "child.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.ParseUint(string(id), 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return // The child has already been reaped.
	}
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if state, err := windows.WaitForSingleObject(h, 1000); err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("read left a child running: state=%d err=%v", state, err)
	}
}
