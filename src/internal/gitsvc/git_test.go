package gitsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"novera/internal/workspace"
)

func helperGitCommand(ctx context.Context, _ string, args ...string) *exec.Cmd {
	helperArgs := append([]string{"-test.run=^TestGitHelperProcess$", "--"}, args...)
	return exec.CommandContext(ctx, os.Args[0], helperArgs...)
}

func testGitService(t *testing.T) *Service {
	t.Helper()
	t.Setenv("NOVERA_GIT_HELPER", "1")
	ws := workspace.New()
	if _, err := ws.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	trustGitWorkspace(t, ws)
	return &Service{ws: ws, command: helperGitCommand}
}

func trustGitWorkspace(t *testing.T, ws *workspace.Service) {
	t.Helper()
	root, generation := workspace.ApprovalWorkspaceIdentity(ws)
	if err := workspace.TrustWorkspace(ws, root, generation); err != nil {
		t.Fatal(err)
	}
}

func TestGitInspectionProtectsStatusAndDiff(t *testing.T) {
	svc := testGitService(t)
	svc.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		verb := firstSubcommand(args)
		i := slices.Index(args, verb)
		for _, setting := range []string{"core.fsmonitor=false", "safe.bareRepository=explicit"} {
			pos := slices.Index(args, setting)
			if pos < 1 || pos >= i || args[pos-1] != "-c" {
				t.Fatalf("missing Git read override %s: %q", setting, args)
			}
		}
		if verb == "diff" || verb == "show" {
			for _, flag := range []string{"--no-ext-diff", "--no-textconv", "--submodule=short"} {
				pos := slices.Index(args, flag)
				if end := slices.Index(args, "--"); pos <= i || (end >= 0 && pos >= end) {
					t.Fatalf("missing diff option %s: %q", flag, args)
				}
			}
		}
		return helperGitCommand(ctx, name, args...)
	}
	if _, err := svc.Status(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UnifiedDiff("file.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Diff("file.txt", "", true); err != nil {
		t.Fatal(err)
	}
}

func TestGitEnvironmentDropsInheritedRepositoryOverrides(t *testing.T) {
	base := []string{
		"Git_Dir=elsewhere", "git_work_tree=elsewhere", "GIT_INDEX_FILE=other",
		"GIT_COMMON_DIR=other", "GIT_NAMESPACE=other", "GIT_OBJECT_DIRECTORY=other",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=other", "GIT_SHALLOW_FILE=other",
		"GIT_CONFIG=other", "git_config_parameters=other", "GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=core.fsmonitor", "GIT_CONFIG_VALUE_0=other",
		"GIT_EXTERNAL_DIFF=other", "git_no_lazy_fetch=0",
		"GIT_CEILING_DIRECTORIES=elsewhere", "GIT_DISCOVERY_ACROSS_FILESYSTEM=1",
		"GIT_EXEC_PATH=elsewhere", "GIT_ATTR_SOURCE=other", "GIT_GRAFT_FILE=other",
		"GIT_REPLACE_REF_BASE=other", "GIT_NO_REPLACE_OBJECTS=1",
	}
	env := nonInteractiveEnv(append(base, "PATH=bin", "GIT_AUTHOR_NAME=Example"))
	for _, inherited := range base {
		if slices.Contains(env, inherited) {
			t.Fatalf("inherited %q", inherited)
		}
	}
	for _, want := range []string{"PATH=bin", "GIT_AUTHOR_NAME=Example", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0"} {
		if !slices.Contains(env, want) {
			t.Fatalf("missing %q", want)
		}
	}
}

func TestStatusPropagatesGitStatusFailure(t *testing.T) {
	svc := testGitService(t)
	t.Setenv("NOVERA_GIT_STATUS_MODE", "fail")

	status, err := svc.Status()
	if err == nil || !strings.Contains(err.Error(), "read git status") {
		t.Fatalf("Status error = %v, want explicit status failure", err)
	}
	if status.Available {
		t.Fatal("a failed status command must not be reported as an available clean repository")
	}
}

func TestStatusDistinguishesProbeFailureFromNonRepository(t *testing.T) {
	t.Run("operational failure", func(t *testing.T) {
		svc := testGitService(t)
		t.Setenv("NOVERA_GIT_PROBE_MODE", "fail")
		_, err := svc.Status()
		if err == nil || !strings.Contains(err.Error(), "probe git repository") {
			t.Fatalf("Status error = %v, want operational probe failure", err)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		svc := testGitService(t)
		t.Setenv("NOVERA_GIT_PROBE_MODE", "not-repo")
		status, err := svc.Status()
		if err != nil || status.Available || !strings.Contains(status.Message, "not a Git repository") {
			t.Fatalf("Status = (%+v, %v), want unavailable non-repository", status, err)
		}
	})

	t.Run("git unavailable", func(t *testing.T) {
		svc := testGitService(t)
		svc.command = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "novera-test-missing-git-tool")
		}
		status, err := svc.Status()
		if err != nil || status.Available || !strings.Contains(status.Message, "Install Git") {
			t.Fatalf("Status = (%+v, %v), want missing Git help", status, err)
		}
	})
}

func TestMutationPinsOneWorkspaceRoot(t *testing.T) {
	svc := testGitService(t)
	svc.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		// Switch between command construction and process creation, including
		// a fresh trust grant for the same path.
		if _, err := svc.ws.Open(svc.ws.Root()); err != nil {
			t.Fatal(err)
		}
		trustGitWorkspace(t, svc.ws)
		return helperGitCommand(ctx, name, args...)
	}
	if _, err := svc.StageAll(); !errors.Is(err, workspace.ErrWorkspaceChanged) {
		t.Fatalf("StageAll after reopen: %v", err)
	}
}

func TestSourceControlRequiresRepositoryRoot(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is unavailable")
	}
	root := t.TempDir()
	if output, err := exec.Command(git, "-C", root, "init").CombinedOutput(); err != nil {
		t.Fatalf("initialize test repository: %v: %s", err, output)
	}
	subfolder := filepath.Join(root, "subfolder")
	if err := os.Mkdir(subfolder, 0o700); err != nil {
		t.Fatal(err)
	}
	ws := workspace.New()
	if _, err := ws.Open(subfolder); err != nil {
		t.Fatal(err)
	}
	trustGitWorkspace(t, ws)
	svc := New(ws)
	svc.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if firstSubcommand(args) != "rev-parse" {
			t.Fatalf("repository command escaped the subfolder guard: %v", args)
		}
		return exec.CommandContext(ctx, name, args...)
	}
	if status, err := svc.Status(); err != nil || status.Available || !strings.Contains(status.Message, "repository root") {
		t.Fatalf("Status in subfolder = %+v, %v", status, err)
	}
	if _, err := svc.StageAll(); !errors.Is(err, errRepositorySubfolder) {
		t.Fatalf("StageAll in subfolder: %v", err)
	}
	if _, err := svc.Stage("file.txt"); !errors.Is(err, errRepositorySubfolder) {
		t.Fatalf("Stage in subfolder: %v", err)
	}
	if _, err := svc.Commit("example", "", "reviewed"); !errors.Is(err, errRepositorySubfolder) {
		t.Fatalf("Commit in subfolder: %v", err)
	}
}

func TestGitRefusesUntrustedReadsAndWrites(t *testing.T) {
	ws := workspace.New()
	if _, err := ws.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	svc := New(ws)
	svc.command = func(context.Context, string, ...string) *exec.Cmd {
		t.Fatal("constructed a Git command in a restricted workspace")
		return nil
	}
	status, err := svc.Status()
	if err != nil || status.Available || status.Message != workspace.ErrUntrusted.Error() {
		t.Fatalf("background status = %+v, %v", status, err)
	}
	if _, err := svc.UnifiedDiff(""); !errors.Is(err, workspace.ErrUntrusted) {
		t.Fatalf("diff = %v", err)
	}
	if _, err := svc.Stage("example"); !errors.Is(err, workspace.ErrUntrusted) {
		t.Fatalf("stage = %v", err)
	}
	if _, err := svc.Commit("subject", "", "reviewed"); !errors.Is(err, workspace.ErrUntrusted) {
		t.Fatalf("commit = %v", err)
	}
	if _, err := svc.git(statusTimeout, "status"); !errors.Is(err, workspace.ErrUntrusted) {
		t.Fatalf("internal command = %v", err)
	}
}

func TestAgentFileDiffIsLiteralAndSingleFile(t *testing.T) {
	svc := testGitService(t)
	if err := os.Mkdir(filepath.Join(svc.ws.Root(), "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	svc.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if !slices.Contains(args, "--literal-pathspecs") {
			t.Fatalf("missing literal pathspec: %v", args)
		}
		if firstSubcommand(args) == "diff" {
			if !slices.Contains(args, "--no-renames") || args[len(args)-2] != "--" {
				t.Fatalf("unsafe diff arguments: %v", args)
			}
			if path := args[len(args)-1]; path != "file.txt" && path != " [abc].txt" {
				t.Fatalf("unexpected or altered path: %q", path)
			}
		}
		return helperGitCommand(ctx, name, args...)
	}
	for _, rel := range []string{"", ".", "../outside", "folder", ":(glob)**"} {
		if _, err := FileDiff(svc, rel); err == nil {
			t.Fatalf("accepted %q", rel)
		}
	}
	if got, err := FileDiff(svc, "file.txt"); err != nil || got == "" {
		t.Fatalf("single file diff = %q, %v", got, err)
	}
	if got, err := FileDiff(svc, " [abc].txt"); err == nil || got != "" {
		t.Fatalf("returned an unrelated file = %q, %v", got, err)
	}
	t.Setenv("NOVERA_GIT_DIFF_MODE", "extra-file")
	if got, err := FileDiff(svc, "file.txt"); err == nil || got != "" {
		t.Fatalf("returned a second file = %q, %v", got, err)
	}
}

func TestStatusRejectsOversizedPorcelainOutput(t *testing.T) {
	svc := testGitService(t)
	t.Setenv("NOVERA_GIT_STATUS_MODE", "huge")

	_, err := svc.Status()
	if !errors.Is(err, errGitOutputTooLarge) {
		t.Fatalf("Status error = %v, want errGitOutputTooLarge", err)
	}
}

func TestParseStatusCapsChangeAmplification(t *testing.T) {
	var raw strings.Builder
	raw.Grow((maxStatusChanges + 1) * 5)
	for i := 0; i <= maxStatusChanges; i++ {
		raw.WriteString("? x\x00")
	}

	snapshot, err := parseStatusZ(raw.String())
	if !errors.Is(err, errGitOutputTooLarge) || snapshot.changes != nil {
		t.Fatalf("parseStatusZ = (%d changes, %v), want nil and errGitOutputTooLarge", len(snapshot.changes), err)
	}
}

func TestUnifiedDiffIsCappedDuringAcquisition(t *testing.T) {
	svc := testGitService(t)
	t.Setenv("NOVERA_GIT_DIFF_MODE", "huge")

	out, err := svc.UnifiedDiff("")
	if err != nil {
		t.Fatalf("UnifiedDiff: %v", err)
	}
	if !strings.Contains(out, "diff truncated") {
		t.Fatalf("missing truncation marker (length %d)", len(out))
	}
	if len(out) > maxDiffBytes+64 {
		t.Fatalf("diff length = %d, want bounded near %d", len(out), maxDiffBytes)
	}
	if !utf8.ValidString(out) {
		t.Fatal("truncated diff is not valid UTF-8")
	}
}

func TestUnifiedDiffSupportsUnbornRepository(t *testing.T) {
	svc := testGitService(t)
	t.Setenv("NOVERA_GIT_HEAD_MODE", "unborn")

	out, err := svc.UnifiedDiff("")
	if err != nil {
		t.Fatalf("UnifiedDiff: %v", err)
	}
	if out != "unborn cached diff\n" {
		t.Fatalf("UnifiedDiff = %q, want unborn cached diff", out)
	}
}

func TestCommitPropagatesStatusFailure(t *testing.T) {
	svc := testGitService(t)
	t.Setenv("NOVERA_GIT_STATUS_MODE", "fail")

	result, err := svc.Commit("subject", "", "reviewed")
	if err == nil || !strings.Contains(err.Error(), "read git status") {
		t.Fatalf("Commit error = %v, want staged status failure", err)
	}
	if result.Message == "No staged changes to commit." {
		t.Fatal("a failed stat command masqueraded as an empty index")
	}
}

func TestGitErrorOutputIsBounded(t *testing.T) {
	svc := testGitService(t)

	_, err := svc.git(statusTimeout, "emit-stderr")
	if err == nil {
		t.Fatal("git error was suppressed")
	}
	if len(err.Error()) > maxGitStderr+64 {
		t.Fatalf("stderr error length = %d, want bounded near %d", len(err.Error()), maxGitStderr)
	}
	if !strings.Contains(err.Error(), "error output truncated") {
		t.Fatal("bounded stderr did not disclose truncation")
	}
}

func TestGitErrorOutputRepairsTruncatedUTF8(t *testing.T) {
	svc := testGitService(t)

	_, err := svc.git(statusTimeout, "emit-stderr-utf8")
	if err == nil {
		t.Fatal("git error was suppressed")
	}
	if !utf8.ValidString(err.Error()) {
		t.Fatal("bounded git error is not valid UTF-8")
	}
}

func TestReadFileLimitedRejectsLargeWorkingFile(t *testing.T) {
	path := t.TempDir() + string(os.PathSeparator) + "large.txt"
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), maxDiffBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}

	data, tooLarge, err := readFileLimited(path, maxDiffBytes)
	if err != nil {
		t.Fatalf("readFileLimited: %v", err)
	}
	if !tooLarge || data != nil {
		t.Fatalf("readFileLimited = (%d bytes, %v), want nil and tooLarge", len(data), tooLarge)
	}
}

func TestGitShowDistinguishesMissingObjectFromFailure(t *testing.T) {
	svc := testGitService(t)

	t.Setenv("NOVERA_GIT_SHOW_MODE", "missing")
	_, exists, err := svc.gitShow(svc.root(), "HEAD:./missing.txt")
	if err != nil || exists {
		t.Fatalf("missing git object = (exists %v, err %v), want false and nil", exists, err)
	}

	t.Setenv("NOVERA_GIT_SHOW_MODE", "fail")
	_, exists, err = svc.gitShow(svc.root(), "HEAD:./file.txt")
	if err == nil || exists {
		t.Fatalf("failed git show = (exists %v, err %v), want false and error", exists, err)
	}
}

func TestCappedBufferDiscardsExcessWithoutShortWrite(t *testing.T) {
	buf := newCappedBuffer(4)
	n, err := buf.Write([]byte("abcdefgh"))
	if err != nil || n != 8 {
		t.Fatalf("Write = (%d, %v), want (8, nil)", n, err)
	}
	if got := buf.String(); got != "abcd" || !buf.truncated {
		t.Fatalf("buffer = %q truncated=%v", got, buf.truncated)
	}
}

func TestTrimTruncatedUTF8(t *testing.T) {
	if got := trimTruncatedUTF8("ascii"); got != "ascii" {
		t.Fatalf("valid ASCII changed to %q", got)
	}
	partial := string(append([]byte("ok"), 0xE2, 0x80))
	if got := trimTruncatedUTF8(partial); got != "ok" {
		t.Fatalf("partial rune trimmed to %q, want %q", got, "ok")
	}
	if got := trimTruncatedUTF8(string([]byte{'a', 0xff, 'b'})); !utf8.ValidString(got) {
		t.Fatalf("invalid input remained invalid: %q", got)
	}
}

// TestGitHelperProcess is executed in a subprocess by helperGitCommand.
func TestGitHelperProcess(t *testing.T) {
	if os.Getenv("NOVERA_GIT_HELPER") != "1" {
		return
	}
	args := helperProcessArgs(os.Args)
	switch {
	case containsArg(args, "config"):
		os.Exit(1)
	case containsArg(args, "emit-stderr-utf8"):
		writeRepeated(os.Stderr, maxGitStderr-1)
		_, _ = os.Stderr.Write([]byte{0xE2, 0x80, 0xA6, 'x'})
		os.Exit(7)
	case containsArg(args, "emit-stderr"):
		writeRepeated(os.Stderr, maxGitStderr+4096)
		os.Exit(7)
	case containsArg(args, "status"):
		switch os.Getenv("NOVERA_GIT_STATUS_MODE") {
		case "fail":
			fmt.Fprint(os.Stderr, "simulated status failure")
			os.Exit(7)
		case "huge":
			writeRepeated(os.Stdout, maxGitOutput+4096)
			os.Exit(0)
		default:
			fmt.Fprint(os.Stdout, "# branch.oid (initial)\x00# branch.head main\x00")
		}
	case containsArg(args, "diff"):
		if containsArg(args, "--stat") {
			if os.Getenv("NOVERA_GIT_STAT_MODE") == "fail" {
				fmt.Fprint(os.Stderr, "simulated stat failure")
				os.Exit(8)
			}
			fmt.Fprint(os.Stdout, "file.txt | 1 +")
			os.Exit(0)
		}
		if os.Getenv("NOVERA_GIT_DIFF_MODE") == "legacy-boundary" {
			writeRepeated(os.Stdout, maxDiffBytes-1)
			_, _ = os.Stdout.Write([]byte{0xe9, '\n', 'x', 'x', 'x', 'x'})
			os.Exit(0)
		}
		if os.Getenv("NOVERA_GIT_DIFF_MODE") == "huge" {
			writeRepeated(os.Stdout, maxDiffBytes+4096)
			os.Exit(0)
		}
		if os.Getenv("NOVERA_GIT_HEAD_MODE") == "unborn" {
			if !containsArg(args, "--cached") {
				fmt.Fprint(os.Stderr, "unborn diff did not use --cached")
				os.Exit(12)
			}
			fmt.Fprintln(os.Stdout, "unborn cached diff")
			os.Exit(0)
		}
		fmt.Fprint(os.Stdout, "diff --git a/file.txt b/file.txt\n")
		if os.Getenv("NOVERA_GIT_DIFF_MODE") == "extra-file" {
			fmt.Fprint(os.Stdout, "diff --git a/other b/other\n")
		}
	case containsArg(args, "branch"):
		fmt.Fprintln(os.Stdout, "main")
	case containsArg(args, "rev-parse"):
		if containsArg(args, "--is-inside-work-tree") {
			switch os.Getenv("NOVERA_GIT_PROBE_MODE") {
			case "fail":
				fmt.Fprint(os.Stderr, "simulated executable failure")
				os.Exit(10)
			case "not-repo":
				fmt.Fprint(os.Stderr, "fatal: not a git repository")
				os.Exit(128)
			default:
				fmt.Fprintln(os.Stdout, "true")
			}
		} else if os.Getenv("NOVERA_GIT_HEAD_MODE") == "unborn" {
			os.Exit(1)
		} else if os.Getenv("NOVERA_GIT_HEAD_MODE") == "fail" {
			fmt.Fprint(os.Stderr, "simulated head refresh failure")
			os.Exit(11)
		} else {
			fmt.Fprintln(os.Stdout, "0123456789abcdef")
		}
	case containsArg(args, "show"):
		switch os.Getenv("NOVERA_GIT_SHOW_MODE") {
		case "missing":
			fmt.Fprint(os.Stderr, "fatal: path 'missing.txt' does not exist in 'HEAD'")
			os.Exit(128)
		case "fail":
			fmt.Fprint(os.Stderr, "simulated object database failure")
			os.Exit(13)
		default:
			fmt.Fprint(os.Stdout, "content")
		}
	case containsArg(args, "add"), containsArg(args, "restore"), containsArg(args, "ls-files"):
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "unexpected helper args: %q", args)
		os.Exit(9)
	}
	os.Exit(0)
}

func helperProcessArgs(args []string) []string {
	for i, arg := range args {
		if arg == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func writeRepeated(dst *os.File, total int) {
	chunk := bytes.Repeat([]byte("x"), 4096)
	for total > 0 {
		n := len(chunk)
		if n > total {
			n = total
		}
		_, _ = dst.Write(chunk[:n])
		total -= n
	}
}
