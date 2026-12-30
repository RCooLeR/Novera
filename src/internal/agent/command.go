package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"novera/internal/settings"
	"novera/internal/workspace"
)

func (s *Service) runCommand(parent context.Context, command string, timeout time.Duration) (string, error) {
	root, generation, err := workspace.TrustedWorkspaceIdentity(s.ws)
	if err != nil {
		return "", err
	}
	return s.runCommandAt(parent, root, generation, command, timeout)
}

// cmd.exe /s strips the outer pair of quotes. Keep the approved shell text
// inside it verbatim, including nested quotes and trailing backslashes.
func windowsCommandLine(command string) string {
	return `cmd.exe /d /s /c "` + command + `"`
}

// cmd.exe silently falls back to the Windows directory for UNC working
// directories. Only offer a command when the shell can use the reviewed root.
func checkCommandDirectory(root string) error {
	if runtime.GOOS == "windows" && (!filepath.IsAbs(root) || len(filepath.VolumeName(root)) != 2 || root[1] != ':') {
		return errors.New("Windows Agent commands require a folder on a drive letter. Network and WSL share paths cannot be used with cmd.exe")
	}
	return nil
}

func (s *Service) runCommandAt(parent context.Context, root string, generation uint64, command string, timeout time.Duration) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", errors.New("command is required")
	}
	// Never run a command with no workspace open — cmd.Dir would default to the
	// app's own process directory, an unexpected and unsafe target.
	if strings.TrimSpace(root) == "" {
		return "", errors.New("open a folder first — refusing to run a command with no workspace")
	}
	// Derive from the run's context so cancelling/timing-out the run also kills
	// the whole owned process tree; cap any single command by the Agent runtime
	// setting and cap output while it is being acquired.
	if timeout <= 0 {
		timeout = time.Duration(settings.DefaultAgentCommandTimeoutSec) * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd, err := newShellCommand(root, command)
	if err != nil {
		return "", fmt.Errorf("prepare command shell: %w", err)
	}
	// Leave space for a truncation marker even at the smallest output limit.
	output := newBoundedCommandOutput(s.toolOutputLimit() - 96)
	cmd.Stdout = output
	cmd.Stderr = output
	// If a shell exits after launching a detached child that inherited its
	// pipes, do not let os/exec wait forever before we can close the tree.
	cmd.WaitDelay = time.Second
	if err := workspace.StartTrustedProcess(s.ws, root, generation, cmd.Start); err != nil {
		return output.String(), fmt.Errorf("command failed to start: %w", err)
	}
	tree, err := ownCommandTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return output.String(), fmt.Errorf("command process-tree ownership failed: %w", err)
	}
	if s.commandStarted != nil {
		s.commandStarted()
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	var runErr error
	select {
	case runErr = <-waited:
	case <-ctx.Done():
		killErr := tree.kill()
		if killErr != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		runErr = <-waited
		if killErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("terminate command process tree: %w", killErr))
		}
	}
	closeErr := tree.close()
	text := output.String()
	if ctx.Err() == context.DeadlineExceeded {
		return text, fmt.Errorf("command timed out after %s", timeout)
	}
	if parent.Err() != nil {
		return text, errors.New("command canceled with its agent run")
	}
	if runErr != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
			return text, fmt.Errorf("command exited with status %d", exitErr.ExitCode())
		}
		if errors.Is(runErr, exec.ErrWaitDelay) {
			return text, errors.New("command left background descendants holding its output stream; the owned process tree was terminated")
		}
		return text, fmt.Errorf("command failed: %w", runErr)
	}
	if closeErr != nil {
		return text, fmt.Errorf("close command process-tree owner: %w", closeErr)
	}
	if strings.TrimSpace(text) == "" {
		return "(no output)", nil
	}
	return text, nil
}
