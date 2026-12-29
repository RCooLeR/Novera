package gitsvc

import (
	"fmt"
	"strings"
)

// rejectNetworkGit blocks silent network operations; those need an explicit,
// user-driven flow. It locates the real subcommand even behind global flags
// (e.g. `git -c k=v -C dir fetch`), so the guard can't be sidestepped by
// prefixing flags before the verb.
func rejectNetworkGit(args []string) error {
	sub := firstSubcommand(args)
	switch sub {
	case "fetch", "pull", "push", "clone", "ls-remote":
		return fmt.Errorf("git %s requires an explicit network workflow", sub)
	}
	return nil
}

// firstSubcommand returns the first non-flag token, skipping git's global flags
// — including the ones that take a separate value argument (-c, -C, --git-dir,
// --work-tree, --namespace, --exec-path, --super-prefix).
func firstSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		if a == "" {
			continue
		}
		if !strings.HasPrefix(a, "-") {
			return strings.ToLower(a)
		}
		switch a {
		case "-c", "-C", "--git-dir", "--work-tree", "--namespace", "--exec-path", "--super-prefix":
			i++ // this flag consumes the following arg as its value
		}
	}
	return ""
}

func nonInteractiveEnv(base []string) []string {
	overrides := []string{
		"LC_ALL=C",
		"LANGUAGE=",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"GCM_INTERACTIVE=Never",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1",
	}
	// Use the workspace selected by cmd.Dir, even when Novera was started
	// inside another Git process with its own repository or index.
	skip := map[string]struct{}{
		"GIT_DIR": {}, "GIT_WORK_TREE": {}, "GIT_COMMON_DIR": {},
		"GIT_INDEX_FILE": {}, "GIT_NAMESPACE": {}, "GIT_OBJECT_DIRECTORY": {},
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": {}, "GIT_SHALLOW_FILE": {},
		"GIT_CONFIG": {}, "GIT_EXTERNAL_DIFF": {},
		"GIT_CEILING_DIRECTORIES": {}, "GIT_DISCOVERY_ACROSS_FILESYSTEM": {},
		"GIT_EXEC_PATH": {}, "GIT_ATTR_SOURCE": {}, "GIT_GRAFT_FILE": {},
		"GIT_REPLACE_REF_BASE": {}, "GIT_NO_REPLACE_OBJECTS": {},
		"GIT_LITERAL_PATHSPECS": {}, "GIT_GLOB_PATHSPECS": {},
		"GIT_NOGLOB_PATHSPECS": {}, "GIT_ICASE_PATHSPECS": {},
	}
	for _, e := range overrides {
		k, _, _ := strings.Cut(e, "=")
		skip[strings.ToUpper(k)] = struct{}{}
	}
	env := make([]string, 0, len(base)+len(overrides))
	for _, e := range base {
		k, _, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		k = strings.ToUpper(k)
		if _, dup := skip[k]; dup || strings.HasPrefix(k, "GIT_CONFIG_") {
			continue
		}
		env = append(env, e)
	}
	return append(env, overrides...)
}

func repoUnavailableMessage(err error) string {
	if err != nil {
		t := strings.ToLower(err.Error())
		if strings.Contains(t, "dubious ownership") || strings.Contains(t, "safe.directory") {
			return "Git blocked this repo for dubious ownership. Run: git config --global --add safe.directory <path>"
		}
	}
	return "This folder is not a Git repository."
}

func isExpectedRepoUnavailable(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "not a git repository") ||
		strings.Contains(text, "not a gitdir") ||
		strings.Contains(text, "dubious ownership") ||
		strings.Contains(text, "safe.directory")
}
