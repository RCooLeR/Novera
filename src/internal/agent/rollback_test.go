package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"novera/internal/workspace"
)

func runTestMutation(s *Service, name string, args map[string]any) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	intent, err := s.buildApprovalIntent("run", "call", name, string(raw), time.Now().Add(time.Minute))
	if err != nil {
		return err
	}
	tools, _ := s.buildTools()
	_, err = tools[name].runFile(args, intent)
	return err
}

func TestRollbackJournal(t *testing.T) {
	root := t.TempDir()
	ws := workspace.New()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	trustTestWorkspace(t, ws)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	j := newRollbackJournal()

	s := &Service{ws: ws, rollback: j}
	if err := runTestMutation(s, "write_file", map[string]any{"path": "a.txt", "content": "changed"}); err != nil {
		t.Fatal(err)
	}
	if err := runTestMutation(s, "write_file", map[string]any{"path": "b.txt", "content": "new file"}); err != nil {
		t.Fatal(err)
	}
	entries := j.list(ws)
	if len(entries) != 2 {
		t.Fatalf("undo records = %d, want 2", len(entries))
	}
	rbB, rbA := entries[0], entries[1]

	// Undo the overwrite -> prior content restored.
	if _, err := j.rollback(ws, rbA.ID); err != nil {
		t.Fatalf("rollback a: %v", err)
	}
	if got, _, _ := workspace.ReadRawBounded(ws, "a.txt", rollbackMaxFileBytes); string(got) != "original" {
		t.Errorf("a.txt not restored, got %q", got)
	}

	// Undo the creation -> file removed.
	if _, err := j.rollback(ws, rbB.ID); err != nil {
		t.Fatalf("rollback b: %v", err)
	}
	if _, existed, _ := workspace.ReadRawBounded(ws, "b.txt", rollbackMaxFileBytes); existed {
		t.Error("b.txt should have been deleted by rollback")
	}

	// Unknown id is an error; journal is now empty.
	if _, err := j.rollback(ws, "rb-999"); err == nil {
		t.Error("expected error for unknown rollback id")
	}
	if n := len(j.list(ws)); n != 0 {
		t.Errorf("journal should be empty after both rollbacks, got %d", n)
	}
}

func TestRollbackRetentionLimits(t *testing.T) {
	j := newRollbackJournal()
	// Reuse one buffer to exercise the capacity accounting without allocating
	// the entire journal budget in the test.
	data := make([]byte, 1, rollbackMaxFileBytes)
	for range rollbackMaxBytes/rollbackMaxFileBytes + 1 {
		j.retainLocked(RollbackEntry{snaps: []fileSnap{{data: data}}})
	}
	if got := len(j.entries); got != rollbackMaxBytes/rollbackMaxFileBytes {
		t.Fatalf("retained %d large entries", got)
	}
	j.retainLocked(RollbackEntry{generation: 1, Tool: "move_file", snaps: []fileSnap{{data: data}}})
	if len(j.entries) != 1 || j.entries[0].snaps[0].data != nil {
		t.Fatal("retained old workspace data or a copy of a moved file")
	}
	for range rollbackMaxEntries {
		j.retainLocked(RollbackEntry{generation: 1})
	}
	if len(j.entries) != rollbackMaxEntries || j.entries[0].Tool == "move_file" {
		t.Fatal("did not evict the oldest entry")
	}
}

func TestRollbackMoveRestoresBothEnds(t *testing.T) {
	root := t.TempDir()
	ws := workspace.New()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	trustTestWorkspace(t, ws)
	if err := os.WriteFile(filepath.Join(root, "from.txt"), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	j := newRollbackJournal()
	s := &Service{ws: ws, rollback: j}
	if err := runTestMutation(s, "move_file", map[string]any{"from": "from.txt", "to": "to.txt"}); err != nil {
		t.Fatal(err)
	}
	rb := j.list(ws)[0]
	intent, err := s.buildApprovalIntent("run", "call", "rollback_file_mutation", `{"id":"rb-1"}`, time.Now().Add(time.Minute))
	if err != nil || len(intent.resources) != 2 || !strings.Contains(intent.canonical, "Move") {
		t.Fatalf("rollback intent missing move endpoints: %v (%d resources)", err, len(intent.resources))
	}
	if _, err := j.rollback(ws, rb.ID); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := workspace.ReadRawBounded(ws, "from.txt", rollbackMaxFileBytes); string(got) != "payload" {
		t.Errorf("from.txt not restored, got %q", got)
	}
	if _, existed, err := workspace.ReadRawBounded(ws, "to.txt", rollbackMaxFileBytes); err != nil || existed {
		t.Errorf("move destination still present after rollback: %v", err)
	}
}

func TestRollbackSnapshotRejectsOversizedFileBeforeMutation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "large.bin")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(rollbackMaxFileBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	ws := workspace.New()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	j := newRollbackJournal()
	if _, err := j.snapshot(ws, "delete_file", "delete large.bin", "large.bin"); !errors.Is(err, workspace.ErrRawTooLarge) {
		t.Fatalf("snapshot error = %v, want ErrRawTooLarge", err)
	}
	if len(j.list(ws)) != 0 {
		t.Fatal("failed snapshot must not publish an incomplete undo entry")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("mutation guard damaged source: %v", err)
	}
	if info.Size() != rollbackMaxFileBytes+1 {
		t.Fatalf("source size = %d after refused snapshot", info.Size())
	}
}

func TestRollbackSnapshotRejectsDirectoryAndPublishesNothing(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "tree"), 0o755); err != nil {
		t.Fatal(err)
	}
	ws := workspace.New()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	j := newRollbackJournal()
	if _, err := j.snapshot(ws, "delete_file", "delete tree", "tree"); !errors.Is(err, workspace.ErrRawNotRegular) {
		t.Fatalf("snapshot error = %v, want ErrRawNotRegular", err)
	}
	if len(j.list(ws)) != 0 {
		t.Fatal("directory snapshot failure must not publish a misleading undo entry")
	}
	if info, err := os.Stat(filepath.Join(root, "tree")); err != nil || !info.IsDir() {
		t.Fatalf("directory was damaged: info=%v err=%v", info, err)
	}
}

func TestCopyFileToolRejectsOversizedSourceBeforeAllocationOrMutation(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "large.bin")
	f, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(rollbackMaxFileBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	ws := workspace.New()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	trustTestWorkspace(t, ws)
	s := &Service{ws: ws, rollback: newRollbackJournal()}
	if err := runTestMutation(s, "copy_file", map[string]any{"from": "large.bin", "to": "copy.bin"}); !errors.Is(err, workspace.ErrRawTooLarge) {
		t.Fatalf("copy_file error = %v, want ErrRawTooLarge", err)
	}
	if _, err := os.Stat(filepath.Join(root, "copy.bin")); !os.IsNotExist(err) {
		t.Fatalf("copy_file published a destination after refusal: %v", err)
	}
	if len(s.rollback.list(ws)) != 0 {
		t.Fatal("failed copy must not publish an undo record")
	}
}

func TestRollbackRejectsChangedWorkspaceAndContent(t *testing.T) {
	ws, root := openApprovalWorkspace(t)
	s := &Service{ws: ws, rollback: newRollbackJournal()}
	if err := runTestMutation(s, "write_file", map[string]any{"path": "created", "content": "agent"}); err != nil {
		t.Fatal(err)
	}
	id := s.rollback.list(ws)[0].ID
	intent, err := s.buildApprovalIntent("run", "call", "rollback_file_mutation", `{"id":"rb-1"}`, time.Now().Add(time.Minute))
	if err != nil || !strings.Contains(intent.canonical, "Delete the file") || len(intent.resources) != 1 {
		t.Fatalf("missing rollback deletion warning: %v", err)
	}
	path := filepath.Join(root, "created")
	if err := os.WriteFile(path, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.validateApprovalIntent(intent); err == nil {
		t.Fatal("approved undo did not expire after a user edit")
	}
	if _, err := s.rollback.rollback(ws, id); !errors.Is(err, workspace.ErrStale) {
		t.Fatalf("undo of user edit = %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "user" {
		t.Fatalf("edited file changed: %q %v", got, err)
	}
	for _, dir := range []string{t.TempDir(), root} {
		if _, err := ws.Open(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "created"), []byte("agent"), 0o600); err != nil {
			t.Fatal(err)
		}
		if len(s.rollback.list(ws)) != 0 {
			t.Fatal("undo point exposed after workspace switch")
		}
		if _, err := s.rollback.rollback(ws, id); !errors.Is(err, workspace.ErrWorkspaceChanged) {
			t.Fatalf("undo across generations = %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "created")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReviewedWriteChecksRevisionAndEncoding(t *testing.T) {
	ws, root := openApprovalWorkspace(t)
	s := &Service{ws: ws, rollback: newRollbackJournal()}
	tools, _ := s.buildTools()
	path := filepath.Join(root, " file")
	if err := os.WriteFile(path, []byte("\xef\xbb\xbfprior"), 0o600); err != nil {
		t.Fatal(err)
	}
	intent, err := s.buildApprovalIntent("run", "call", "write_file", `{"path":" file","content":"next"}`, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"path": " file", "content": "next"}
	if _, err := tools["write_file"].runFile(args, intent); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "\xef\xbb\xbfnext" {
		t.Fatalf("replacement bytes = %q, %v", got, err)
	}
	if _, err := tools["write_file"].runFile(args, intent); !errors.Is(err, workspace.ErrStale) {
		t.Fatalf("write on stale approval = %v", err)
	}
	if err := runTestMutation(s, "move_file", map[string]any{"from": " file", "to": " file"}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("move to occupied destination = %v", err)
	}
	if got := len(s.rollback.list(ws)); got != 1 {
		t.Fatalf("undo records after two failed mutations = %d, want 1", got)
	}
}

type editBeforePublication func(string)

func (edit editBeforePublication) Suppress(path string) { edit(path) }

func TestRollbackChecksRevisionAtPublication(t *testing.T) {
	ws, root := openApprovalWorkspace(t)
	s := &Service{ws: ws, rollback: newRollbackJournal()}
	path := filepath.Join(root, "a.txt")
	if err := os.WriteFile(path, []byte("prior"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runTestMutation(s, "append_file", map[string]any{"path": "a.txt", "content": " more"}); err != nil {
		t.Fatal(err)
	}
	workspace.WireSelfWriteNotifier(ws, editBeforePublication(func(name string) {
		if err := os.WriteFile(name, []byte("external edit"), 0o600); err != nil {
			t.Fatal(err)
		}
	}))
	if _, err := s.rollback.rollback(ws, "rb-1"); !errors.Is(err, workspace.ErrStale) {
		t.Fatalf("rollback during an external edit = %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "external edit" {
		t.Fatalf("external edit changed: %q, %v", got, err)
	}
}

func TestRollbackRefusesRecreatedMoveSource(t *testing.T) {
	ws, root := openApprovalWorkspace(t)
	s := &Service{ws: ws, rollback: newRollbackJournal()}
	source := filepath.Join(root, "source")
	if err := os.WriteFile(source, []byte("agent moved this"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runTestMutation(s, "move_file", map[string]any{"from": "source", "to": "dest"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("new file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rollback.rollback(ws, "rb-1"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("rollback to occupied source = %v", err)
	}
	for name, want := range map[string]string{"source": "new file", "dest": "agent moved this"} {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Fatalf("changed %s: %q, %v", name, got, err)
		}
	}
}

func TestRollbackDoesNotRemoveReplacementDirectory(t *testing.T) {
	ws, root := openApprovalWorkspace(t)
	s := &Service{ws: ws, rollback: newRollbackJournal()}
	if err := runTestMutation(s, "write_file", map[string]any{"path": "created", "content": "initial"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "created")
	if err := os.Rename(dir, filepath.Join(root, "saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dir, "child")
	if err := os.WriteFile(child, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rollback.rollback(ws, "rb-1"); !errors.Is(err, workspace.ErrRawNotRegular) {
		t.Fatalf("rollback over directory = %v", err)
	}
	if _, err := os.Stat(child); err != nil {
		t.Fatal(err)
	}
}
