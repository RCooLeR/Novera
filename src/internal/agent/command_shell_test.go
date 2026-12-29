package agent

import (
	"context"
	"testing"
)

func TestWindowsCommandLinePreservesApprovedText(t *testing.T) {
	for _, test := range []struct{ command, want string }{
		{`echo "x"`, `cmd.exe /d /s /c "echo "x""`},
		{`cd "src dir" && go test -run "TestA"`, `cmd.exe /d /s /c "cd "src dir" && go test -run "TestA""`},
		{`"C:\Program Files\tool.exe" "a & b"`, `cmd.exe /d /s /c ""C:\Program Files\tool.exe" "a & b""`},
		{`  echo π  `, `cmd.exe /d /s /c "  echo π  "`},
		{`echo C:\path\`, `cmd.exe /d /s /c "echo C:\path\"`},
	} {
		if got := windowsCommandLine(test.command); got != test.want {
			t.Errorf("command line = %q, want %q", got, test.want)
		}
	}
}

func TestShellCommandUsesReviewedDirectory(t *testing.T) {
	root := t.TempDir()
	cmd, err := newShellCommand(root, `echo "a b"`)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Dir != root {
		t.Fatalf("working directory = %q, want %q", cmd.Dir, root)
	}

	// Never fall back to a newly opened folder when the approved root was empty.
	s := commandTestService(t)
	if _, err := s.runCommandAt(context.Background(), "", 0, "echo hello", 0); err == nil {
		t.Fatal("accepted command without an approved workspace")
	}
}
