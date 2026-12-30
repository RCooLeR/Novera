package agent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"novera/internal/workspace"
)

// Refuse mutations that cannot be captured within the per-file undo budget.
const rollbackMaxFileBytes = 8 << 20 // 8 MiB

// Limit both small edits and the total memory retained by larger snapshots.
const (
	rollbackMaxEntries = 50
	rollbackMaxBytes   = 64 << 20
)

// fileSnap is the prior state of one path before a mutation: its bytes, or a
// marker that it did not exist (so undo deletes a created file).
type fileSnap struct {
	path   string
	before string // SHA-256 or empty for a missing entry
	after  string
	data   []byte
}

// RollbackEntry is one undoable mutation, surfaced to the model via list_rollbacks.
type RollbackEntry struct {
	ID    string   `json:"id"`
	Time  string   `json:"time"`
	Tool  string   `json:"tool"`
	Label string   `json:"label"`
	Files []string `json:"files"`

	taskID     string
	snaps      []fileSnap // prior states, restored on rollback (not serialized)
	root       string
	generation uint64
}

// rollbackJournal is an in-memory ring of recent mutation snapshots so the agent
// can undo file changes it made. It is intentionally session-scoped (lost on app
// restart) — an undo facility, not durable version history.
type rollbackJournal struct {
	mu      sync.Mutex
	taskID  string
	entries []RollbackEntry // oldest..newest
	seq     int
}

func newRollbackJournal() *rollbackJournal { return &rollbackJournal{} }

// snapshot prepares an unpublished undo point. Only commit may publish it.
func (j *rollbackJournal) snapshot(ws *workspace.Service, tool, label string, paths ...string) (RollbackEntry, error) {
	root, generation := workspace.ApprovalWorkspaceIdentity(ws)
	snaps := make([]fileSnap, 0, len(paths))
	display := make([]string, 0, len(paths))
	for _, p := range paths {
		data, existed, err := workspace.ReadRawBounded(ws, p, rollbackMaxFileBytes)
		if err != nil {
			return RollbackEntry{}, fmt.Errorf("cannot create undo snapshot for %q: %w; mutation was not performed", p, err)
		}
		snaps = append(snaps, fileSnap{path: p, before: fileRevision(data, existed), data: data})
		display = append(display, p)
	}
	return RollbackEntry{
		root:       root,
		generation: generation,
		Tool:       tool,
		Label:      label,
		Files:      display,
		snaps:      snaps,
	}, nil
}

func fileRevision(data []byte, existed bool) string {
	if !existed {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (s *Service) writeReviewedText(approved approvalIntentState, tool, path, content string) (RollbackEntry, error) {
	fc, err := s.readAgentFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return RollbackEntry{}, err
	}
	if fc.Binary || fc.TooLarge {
		return RollbackEntry{}, errors.New("cannot write a binary or oversized file")
	}
	if strings.Contains(fc.Content, "\n") {
		content = matchLineEndings(fc.Content, content)
	}
	if tool == "append_file" {
		content = fc.Content + content
	}
	return s.commitText(approved, tool, path, content, fc)
}

func (s *Service) commitText(approved approvalIntentState, tool, path, content string, fc workspace.FileContent) (RollbackEntry, error) {
	if err := checkRevision(approved.resources, path, fc.Revision); err != nil {
		return RollbackEntry{}, err
	}
	e, err := s.rollback.snapshot(s.ws, tool, tool+" "+path, path)
	if err != nil {
		return RollbackEntry{}, err
	}
	data, err := workspace.EncodeFileTextPreserving(content, fc.Encoding, e.snaps[0].data)
	if err != nil {
		return RollbackEntry{}, err
	}
	return s.rollback.commit(s.ws, approved, e, data)
}

func checkRevision(resources []workspace.ApprovalResourceIdentity, path, revision string) error {
	for _, resource := range resources {
		if resource.Path == filepath.ToSlash(path) {
			if resource.State == "missing" && revision == "" ||
				resource.State == "file-sha256" && resource.Revision == revision {
				return nil
			}
			break
		}
	}
	return fmt.Errorf("%q differs from the approved file: %w", path, workspace.ErrStale)
}

// commit derives the expected result from the operation, never from a later
// read that could accidentally adopt another writer's changes as our own.
func (j *rollbackJournal) commit(ws *workspace.Service, approved approvalIntentState, e RollbackEntry, data []byte) (RollbackEntry, error) {
	if e.root != approved.workspaceRoot || e.generation != approved.workspaceGeneration {
		return RollbackEntry{}, workspace.ErrWorkspaceChanged
	}
	for _, snap := range e.snaps {
		if err := checkRevision(approved.resources, snap.path, snap.before); err != nil {
			return RollbackEntry{}, err
		}
	}
	source := &e.snaps[0]
	change := workspace.FileMutation{Path: source.path, Revision: source.before}
	switch e.Tool {
	case "move_file":
		dest := &e.snaps[1]
		if dest.before != "" {
			return RollbackEntry{}, os.ErrExist
		}
		change.MoveTo = dest.path
		dest.after = source.before
	case "delete_file":
		change.Delete = true
	default:
		change.Data = data
		source.after = fileRevision(data, true)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := workspace.ApplyFileMutation(ws, e.root, e.generation, change); err != nil {
		return RollbackEntry{}, err
	}
	e.taskID = j.taskID
	j.seq++
	e.ID = fmt.Sprintf("rb-%d", j.seq)
	e.Time = time.Now().Format(time.RFC3339)
	j.retainLocked(e)
	return e, nil
}

func (j *rollbackJournal) retainLocked(e RollbackEntry) {
	// A move is reversed by renaming the destination. No copy is needed.
	if e.Tool == "move_file" {
		for i := range e.snaps {
			e.snaps[i].data = nil
		}
	}
	j.entries = append(j.entries, e)
	remaining := rollbackMaxBytes
	for i := len(j.entries) - 1; i >= 0; i-- {
		entry := j.entries[i]
		for _, snap := range entry.snaps {
			remaining -= cap(snap.data)
		}
		if remaining < 0 || len(j.entries)-i > rollbackMaxEntries ||
			entry.root != e.root || entry.generation != e.generation {
			j.entries = slices.Delete(j.entries, 0, i+1)
			return
		}
	}
}

// list returns undo points, newest first.
func (j *rollbackJournal) list(ws *workspace.Service) []RollbackEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	root, generation := workspace.ApprovalWorkspaceIdentity(ws)
	var out []RollbackEntry
	for i := len(j.entries) - 1; i >= 0; i-- {
		if e := j.entries[i]; e.root == root && e.generation == generation && e.taskID == j.taskID {
			out = append(out, e)
		}
	}
	return out
}

func (j *rollbackJournal) lookup(ws *workspace.Service, id string) (RollbackEntry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, e, err := j.lookupLocked(ws, id)
	return e, err
}

func (j *rollbackJournal) lookupLocked(ws *workspace.Service, id string) (int, RollbackEntry, error) {
	root, generation := workspace.ApprovalWorkspaceIdentity(ws)
	for i := range j.entries {
		e := j.entries[i]
		if e.ID == id && e.taskID == j.taskID {
			if e.root != root || e.generation != generation {
				return -1, RollbackEntry{}, workspace.ErrWorkspaceChanged
			}
			return i, e, nil
		}
	}
	return -1, RollbackEntry{}, fmt.Errorf("no rollback point %q in the current workspace", id)
}

// rollback inverts a move with one exclusive rename so a recreated source
// or a changed destination cannot cause a partial two-file restore.
func (j *rollbackJournal) rollback(ws *workspace.Service, id string) (RollbackEntry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	idx, e, err := j.lookupLocked(ws, id)
	if err != nil {
		return RollbackEntry{}, err
	}
	snap := e.snaps[0]
	change := workspace.FileMutation{Path: snap.path, Revision: snap.after, Delete: snap.before == "", Data: snap.data}
	if e.Tool == "move_file" {
		dest := e.snaps[1]
		change = workspace.FileMutation{Path: dest.path, Revision: dest.after, MoveTo: snap.path}
	}
	if err := workspace.ApplyFileMutation(ws, e.root, e.generation, change); err != nil {
		return RollbackEntry{}, err
	}
	j.entries = slices.Delete(j.entries, idx, idx+1)
	return e, nil
}
