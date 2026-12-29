package workspace

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"novera/internal/paths"
)

func TestWorkspaceRefusesJunctionTraversal(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeFixture(t, outside, "file.txt")
	link := filepath.Join(root, "junction")
	if err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, outside).Run(); err != nil {
		t.Fatalf("create test junction: %v", err)
	}
	s := openTransformTestWorkspace(t, root)
	const rel = "junction/file.txt"
	if _, err := s.ReadFile(rel); !errors.Is(err, paths.ErrEscapesWorkspace) {
		t.Errorf("read through junction: %v", err)
	}
	if _, err := CaptureApprovalResource(s, rel); !errors.Is(err, paths.ErrEscapesWorkspace) {
		t.Errorf("approval through junction: %v", err)
	}
	if _, err := s.CreateFile("junction/missing/file.txt"); !errors.Is(err, paths.ErrEscapesWorkspace) {
		t.Errorf("create through junction: %v", err)
	}
	if _, err := s.PrepareDelete(rel, false); !errors.Is(err, paths.ErrEscapesWorkspace) {
		t.Errorf("delete through junction: %v", err)
	}
	assertTransformFileContent(t, filepath.Join(outside, "file.txt"), "package x\n// TODO: do it\n")
}
