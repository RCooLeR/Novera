package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func recoveryWorkspace(t *testing.T) (*Service, *DraftRecovery, string) {
	t.Helper()
	ws := New()
	info, err := ws.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return ws, NewDraftRecovery(ws), info.Root
}

func TestDraftRecoveryScopeAndLease(t *testing.T) {
	ws, recovery, root := recoveryWorkspace(t)
	draft := RecoveryDraft{Path: "notes.txt", Content: "unsaved", Revision: "base", Encoding: "utf-8"}
	first, err := recovery.Begin(root)
	if err != nil || len(first.Drafts) != 0 {
		t.Fatalf("begin = %+v, %v", first, err)
	}
	if ok, err := recovery.Store(first.Lease, 1, []RecoveryDraft{draft}); err != nil || !ok {
		t.Fatalf("store = %v, %v", ok, err)
	}
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	if ok, err := recovery.Store(first.Lease, 2, nil); err != nil || ok {
		t.Fatalf("accepted old renderer lease: %v, %v", ok, err)
	}
	second, err := recovery.Begin(root)
	if err != nil || len(second.Drafts) != 1 || second.Drafts[0] != draft {
		t.Fatalf("reattach = %+v, %v", second, err)
	}
	if ok, err := recovery.Store(second.Lease, 2, nil); err != nil || !ok {
		t.Fatalf("discard = %v, %v", ok, err)
	}
	if ok, err := recovery.Store(second.Lease, 1, []RecoveryDraft{draft}); err != nil || ok || HasRecoveryDrafts(ws) {
		t.Fatalf("older edit resurrected discarded draft: %v, %v", ok, err)
	}
	if ok, err := recovery.Store(second.Lease, 3, []RecoveryDraft{draft}); err != nil || !ok {
		t.Fatalf("second store = %v, %v", ok, err)
	}
	next, err := ws.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recovery.Begin(root); err == nil {
		t.Fatal("a different current root exposed recovery")
	}
	newRoot, err := recovery.Begin(next.Root)
	if err != nil || len(newRoot.Drafts) != 0 || HasRecoveryDrafts(ws) {
		t.Fatalf("draft crossed folder boundary: %+v, %v", newRoot, err)
	}
}

func TestDraftRecoveryExcludesProtectedNamesAndBoundsInput(t *testing.T) {
	ws, recovery, root := recoveryWorkspace(t)
	opened, err := recovery.Begin(root)
	if err != nil {
		t.Fatal(err)
	}
	drafts := []RecoveryDraft{
		{Path: "notes.txt", Content: "eligible", Revision: "base"},
		{Path: "nested/.env.local", Content: "protected fixture", Revision: "base"},
		{Path: "../outside.txt", Content: "outside fixture", Revision: "base"},
	}
	if ok, err := recovery.Store(opened.Lease, 1, drafts); err != nil || ok {
		t.Fatalf("protected snapshot = %v, %v", ok, err)
	}
	if ok, err := recovery.Store(opened.Lease, 2, []RecoveryDraft{{Path: "large.txt", Revision: "base", Content: strings.Repeat("x", maxRecoveryDraft+1)}}); err == nil || ok {
		t.Fatalf("oversized snapshot = %v, %v", ok, err)
	}
	current, err := recovery.Begin(root)
	if err != nil || len(current.Drafts) != 1 || current.Drafts[0].Path != "notes.txt" {
		t.Fatalf("protected or oversized content was retained: %+v, %v", current, err)
	}
	ws.Close()
	if HasRecoveryDrafts(ws) {
		t.Fatal("close retained drafts")
	}
}

func TestDraftRecoveryRejectsReplacedFolderAtSamePath(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	ws := New()
	info, err := ws.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	recovery := NewDraftRecovery(ws)
	first, err := recovery.Begin(info.Root)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := recovery.Store(first.Lease, 1, []RecoveryDraft{{Path: "notes.txt", Revision: "base", Content: "old draft"}}); err != nil || !ok {
		t.Fatalf("store = %v, %v", ok, err)
	}
	if err := os.Rename(root, filepath.Join(parent, "old-project")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := recovery.Begin(info.Root); err == nil {
		t.Fatal("replacement directory received recovery access")
	}
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	if snapshot, err := recovery.Begin(info.Root); err != nil || len(snapshot.Drafts) != 0 {
		t.Fatalf("replacement directory inherited drafts: %+v, %v", snapshot, err)
	}
}
