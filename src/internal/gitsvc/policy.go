package gitsvc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

func (s *Service) gitOptions(root gitWorkspace, verb string) ([]string, error) {
	options := []string{
		"--no-pager",
		"-c", "core.fsmonitor=false",
		"-c", "safe.bareRepository=explicit",
		"-c", "core.quotepath=false",
	}
	if isGitMutation(verb) {
		options = append(options, "-c", "core.hooksPath=/dev/null")
	}
	switch verb {
	case "add", "restore", "rm", "status", "diff":
		filters, err := s.filterOverrides(root)
		if err != nil {
			return nil, err
		}
		options = append(options, filters...)
	}
	return options, nil
}

func (s *Service) matchingConfig(root gitWorkspace, args ...string) (string, error) {
	out, err := s.gitAt(root, statusTimeout, append([]string{"config", "--null", "--get-regexp"}, args...)...)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return "", nil // no matching keys
	}
	return out, err
}

func (s *Service) hasHooks(root gitWorkspace, events ...string) (bool, error) {
	// Git can register multiple named commands per event in any config
	// scope. Only read event names, never the commands themselves.
	config, err := s.matchingConfig(root, `^hook\..*\.event$`)
	if err != nil {
		return false, fmt.Errorf("check configured Git hooks: %w", err)
	}
	for entry := range strings.SplitSeq(config, "\x00") {
		_, event, _ := strings.Cut(entry, "\n")
		if slices.Contains(events, strings.TrimSpace(event)) {
			return true, nil
		}
	}
	hooks, err := s.optionalGitConfig(root, "--path", "core.hooksPath")
	if err != nil {
		return false, fmt.Errorf("check Git hook policy: %w", err)
	}
	if hooks == "/dev/null" || hooks == os.DevNull {
		return false, nil
	}
	if hooks == "" {
		commonDir, err := s.gitAt(root, statusTimeout, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return false, err
		}
		hooks = filepath.Join(strings.TrimSuffix(commonDir, "\n"), "hooks")
	} else if !filepath.IsAbs(hooks) {
		hooks = filepath.Join(root.path, hooks)
	}
	for _, hook := range events {
		for _, suffix := range []string{"", ".exe"} {
			if _, err := os.Stat(filepath.Join(hooks, hook+suffix)); err == nil {
				return true, nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return false, err
			}
		}
	}
	return false, nil
}

// Git may need a clean filter even for a status refresh. Clear the commands
// and require conversion so Git refuses affected files instead of storing
// their raw bytes. Unused drivers (e.g. a global LFS install) stay harmless.
func (s *Service) filterOverrides(root gitWorkspace) ([]string, error) {
	keys, err := s.matchingConfig(root, "--name-only", `^filter\..*\.(clean|smudge|process)$`)
	if err != nil {
		return nil, fmt.Errorf("check Git filters: %w", err)
	}
	seen := map[string]bool{}
	var args []string
	for key := range strings.SplitSeq(keys, "\x00") {
		if key == "" {
			continue
		}
		end := strings.LastIndexByte(key, '.')
		if end <= len("filter.") || !strings.HasPrefix(key, "filter.") {
			return nil, errors.New("Cannot identify the Git filter. Use Terminal for this repository.")
		}
		driver := key[:end]
		if seen[driver] {
			continue
		}
		if !utf8.ValidString(driver) || strings.ContainsAny(driver, "=\r\n") || len(driver) > 256 || len(seen) >= 64 {
			return nil, errors.New("Unsupported Git filter configuration. Use Terminal for this repository.")
		}
		seen[driver] = true
		args = append(args, "-c", driver+".clean=", "-c", driver+".smudge=", "-c", driver+".process=", "-c", driver+".required=true")
	}
	return args, nil
}
