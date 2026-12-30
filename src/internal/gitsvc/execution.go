package gitsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"novera/internal/workspace"
)

// --- git execution ---

func (s *Service) root() gitWorkspace {
	path, generation, err := workspace.TrustedWorkspaceIdentity(s.ws)
	return gitWorkspace{path: path, generation: generation, err: err}
}

func (s *Service) git(timeout time.Duration, args ...string) (string, error) {
	return s.gitAt(s.root(), timeout, args...)
}

func (s *Service) gitAt(root gitWorkspace, timeout time.Duration, args ...string) (string, error) {
	out, truncated, err := s.gitOutputAt(root, timeout, maxGitOutput, args...)
	if err != nil {
		return "", err
	}
	if truncated {
		return "", errGitOutputTooLarge
	}
	return out, nil
}

// gitRun is for mutating commands whose stdout is informational. It still
// bounds acquisition, but a successful mutation is not misreported as failed
// merely because its informational output exceeded the display budget.
func (s *Service) gitRun(timeout time.Duration, args ...string) error {
	return s.gitRunAt(s.root(), timeout, args...)
}

func (s *Service) gitRunAt(root gitWorkspace, timeout time.Duration, args ...string) error {
	_, _, err := s.executeGitAt(root, timeout, maxGitOutput, args...)
	return err
}

func (s *Service) gitOutput(timeout time.Duration, stdoutLimit int, args ...string) (string, bool, error) {
	return s.gitOutputAt(s.root(), timeout, stdoutLimit, args...)
}

func (s *Service) gitOutputAt(root gitWorkspace, timeout time.Duration, stdoutLimit int, args ...string) (string, bool, error) {
	// Background and Agent reads share these overrides. Callers supply the
	// verb first so diff options always precede revisions and pathspecs.
	read := []string{"--literal-pathspecs"}
	if len(args) > 0 && (args[0] == "diff" || args[0] == "show") {
		read = append(read, args[0], "--no-ext-diff", "--no-textconv", "--submodule=short")
		args = args[1:]
	}
	return s.executeGitAt(root, timeout, stdoutLimit, append(read, args...)...)
}

func (s *Service) executeGitAt(root gitWorkspace, timeout time.Duration, stdoutLimit int, args ...string) (string, bool, error) {
	if root.err != nil {
		return "", false, root.err
	}
	if err := rejectNetworkGit(args); err != nil {
		return "", false, err
	}
	verb := firstSubcommand(args)
	mutation := isGitMutation(verb)
	options, err := s.gitOptions(root, verb)
	if err != nil {
		return "", false, err
	}
	args = append(options, args...)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := s.command
	if command == nil {
		command = exec.CommandContext
	}
	cmd := command(ctx, "git", args...)
	cmd.Dir = root.path
	cmd.Env = nonInteractiveEnv(os.Environ())
	cmd.WaitDelay = gitWaitDelay
	hideWindow(cmd)
	attach, release, err := prepareGitProcessTree(cmd)
	if err != nil {
		return "", false, fmt.Errorf("prepare Git process tree: %w", err)
	}
	defer release()
	start := func() error {
		if err := cmd.Start(); err != nil {
			return err
		}
		if err := attach(); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return fmt.Errorf("own Git process tree: %w", err)
		}
		if ctx.Err() != nil {
			_ = cmd.Cancel()
		}
		return nil
	}
	stdout := newCappedBuffer(stdoutLimit)
	stderr := newCappedBuffer(maxGitStderr)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = workspace.StartTrustedProcess(s.ws, root.path, root.generation, start)
	if err == nil {
		err = cmd.Wait()
	}
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// Wrap the sentinel so callers can distinguish a timeout from a normal
		// non-zero exit (e.g. "path absent at HEAD") via errors.Is.
		if mutation {
			return "", stdout.truncated, fmt.Errorf("git %s timed out: %w. If later commands report a Git lock, check that other Git processes have exited before retrying", verb, context.DeadlineExceeded)
		}
		return "", stdout.truncated, fmt.Errorf("git %s timed out: %w", verb, context.DeadlineExceeded)
	}
	if err != nil {
		msg := strings.TrimSpace(trimTruncatedUTF8(stderr.String()))
		if msg == "" {
			msg = err.Error()
		} else if stderr.truncated {
			msg += "\n...(git error output truncated)"
		}
		if strings.Contains(msg, "filter") && strings.Contains(msg, "failed") {
			msg += "\nUse Terminal to run this repository's Git filters."
		}
		return "", stdout.truncated, fmt.Errorf("%s: %w", msg, err)
	}
	return stdout.String(), stdout.truncated, nil
}

func isGitMutation(verb string) bool {
	switch verb {
	case "add", "restore", "rm", "write-tree", "commit-tree", "update-ref":
		return true
	default:
		return false
	}
}

type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newCappedBuffer(limit int) *cappedBuffer {
	if limit < 0 {
		limit = 0
	}
	return &cappedBuffer{limit: limit}
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	written := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		keep := len(p)
		if keep > remaining {
			keep = remaining
		}
		_, _ = b.buf.Write(p[:keep])
	}
	if len(p) > remaining {
		b.truncated = true
	}
	return written, nil
}

func (b *cappedBuffer) String() string { return b.buf.String() }
