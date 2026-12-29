package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"novera/internal/paths"
)

func TestWorkspaceTrustFollowsOnlyOneSuccessfulOpen(t *testing.T) {
	ws := New()
	if _, err := TrustedRoot(ws); !errors.Is(err, paths.ErrNoWorkspace) {
		t.Fatalf("trust before open = %v", err)
	}
	if _, err := ws.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	root, generation := ApprovalWorkspaceIdentity(ws)
	if _, err := TrustedRoot(ws); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("new folder trust = %v", err)
	}
	starts := 0
	start := func() error { starts++; return nil }
	if err := StartTrustedProcess(ws, root, generation, start); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("untrusted launch = %v", err)
	}
	if err := TrustWorkspace(ws, t.TempDir(), generation); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("mismatched confirmation = %v", err)
	}
	if err := TrustWorkspace(ws, root, generation); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Open(filepath.Join(root, "missing")); err == nil {
		t.Fatal("opened missing folder")
	}
	if err := StartTrustedProcess(ws, root, generation, start); err != nil {
		t.Fatalf("failed switch lost current trust: %v", err)
	}
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	if err := TrustWorkspace(ws, root, generation); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("stale trust grant = %v", err)
	}
	if _, err := TrustedRoot(ws); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("reopened folder trust = %v", err)
	}
	_, next := ApprovalWorkspaceIdentity(ws)
	if err := TrustWorkspace(ws, root, next); err != nil {
		t.Fatal(err)
	}
	if err := StartTrustedProcess(ws, root, generation, start); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("stale launch after new consent = %v", err)
	}
	ws.Close()
	if _, err := TrustedRoot(ws); !errors.Is(err, paths.ErrNoWorkspace) || starts != 1 {
		t.Fatalf("after close: error = %v, launches = %d", err, starts)
	}
}

func TestTrustRejectsReplacementDirectory(t *testing.T) {
	ws := New()
	base := t.TempDir()
	dir := filepath.Join(base, "open")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Open(dir); err != nil {
		t.Fatal(err)
	}
	root, generation := ApprovalWorkspaceIdentity(ws)
	if err := TrustWorkspace(ws, root, generation); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, filepath.Join(base, "previous")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	err := StartTrustedProcess(ws, root, generation, func() error {
		t.Fatal("process launched in replacement folder")
		return nil
	})
	if !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("replaced directory launch = %v", err)
	}
}

func TestFilteredScansExcludeDeniedPaths(t *testing.T) {
	ws := New()
	root := t.TempDir()
	writeFixture(t, root, "allowed/x.go")
	writeFixture(t, root, "denied/y.go")
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	allow := func(base, rel string) bool {
		return base == ws.Root() && rel == "allowed/x.go"
	}
	matches, err := SearchFiltered(t.Context(), ws, "package", false, allow)
	if err != nil || len(matches.Matches) != 1 || matches.Matches[0].Path != "allowed/x.go" {
		t.Fatalf("filtered search = %+v, %v", matches, err)
	}
	diagnostics, err := DiagnosticsFiltered(t.Context(), ws, allow)
	if err != nil || len(diagnostics.Items) != 1 || diagnostics.Items[0].Path != "allowed/x.go" {
		t.Fatalf("filtered diagnostics = %+v, %v", diagnostics, err)
	}
}
