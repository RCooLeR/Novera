package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"novera/internal/paths"
)

const (
	maxRecoveryDrafts = 16
	maxRecoveryDraft  = 512 << 10
	maxRecoveryBytes  = 4 << 20
)

// RecoveryDraft is an unsaved regular text buffer held in the running host.
// Detached drafts can only be saved to a new destination.
type RecoveryDraft struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
	Detached bool   `json:"detached"`
}

type DraftRecoverySnapshot struct {
	Lease  string          `json:"lease"`
	Drafts []RecoveryDraft `json:"drafts"`
}

// DraftRecovery has no persistence beyond this process. The workspace mutex
// covers lease updates and root commits under the same lock.
type DraftRecovery struct{ ws *Service }

func NewDraftRecovery(ws *Service) *DraftRecovery { return &DraftRecovery{ws: ws} }

type draftRecoveryState struct {
	rootInfo os.FileInfo
	serial   uint64
	lease    string
	sequence uint64
	drafts   []RecoveryDraft
}

func (state *draftRecoveryState) enterRoot(oldRoot, newRoot string, info os.FileInfo) {
	if oldRoot != newRoot || info == nil || state.rootInfo == nil || !os.SameFile(state.rootInfo, info) {
		state.drafts = nil
	}
	state.rootInfo = info
	state.lease = ""
	state.sequence = 0
}

// Begin replaces the renderer's lease without changing the pending drafts.
func (s *DraftRecovery) Begin(root string) (DraftRecoverySnapshot, error) {
	s.ws.mu.RLock()
	generation := s.ws.rootGeneration
	current := root != "" && s.ws.root == root
	s.ws.mu.RUnlock()
	if !current {
		return DraftRecoverySnapshot{}, ErrWorkspaceChanged
	}
	actual, err := os.Lstat(root)
	if err != nil {
		return DraftRecoverySnapshot{}, ErrWorkspaceChanged
	}
	s.ws.mu.Lock()
	defer s.ws.mu.Unlock()
	state := &s.ws.draftRecovery
	if s.ws.rootGeneration != generation || s.ws.root != root || state.rootInfo == nil || !os.SameFile(state.rootInfo, actual) {
		return DraftRecoverySnapshot{}, ErrWorkspaceChanged
	}
	state.serial++
	state.lease = strconv.FormatUint(state.serial, 10)
	state.sequence = 0
	return DraftRecoverySnapshot{Lease: state.lease, Drafts: append([]RecoveryDraft{}, state.drafts...)}, nil
}

// Store replaces the snapshot only for the current renderer and workspace.
// Late edit batches cannot undo a newer save or discard.
func (s *DraftRecovery) Store(lease string, sequence uint64, drafts []RecoveryDraft) (bool, error) {
	s.ws.mu.RLock()
	root := s.ws.root
	current := lease != "" && lease == s.ws.draftRecovery.lease && sequence > s.ws.draftRecovery.sequence
	rootInfo := s.ws.draftRecovery.rootInfo
	s.ws.mu.RUnlock()
	if root == "" || !current {
		return false, nil
	}
	actual, err := os.Lstat(root)
	if err != nil || rootInfo == nil || !os.SameFile(rootInfo, actual) {
		return false, ErrWorkspaceChanged
	}

	// Reject oversized input before keeping any of it. Drop protected or linked
	// resources from otherwise valid batches without retaining their contents.
	if len(drafts) > maxRecoveryDrafts {
		return false, errors.New("too many text recovery drafts")
	}
	accepted := make([]RecoveryDraft, 0, len(drafts))
	bytes := 0
	for _, draft := range drafts {
		if len(draft.Content) > maxRecoveryDraft || len(draft.Path) > 4096 || len(draft.Revision) > 128 || len(draft.Encoding) > 64 {
			return false, errors.New("text recovery draft exceeds its size limit")
		}
		bytes += len(draft.Content) + len(draft.Path) + len(draft.Revision) + len(draft.Encoding)
		if bytes > maxRecoveryBytes {
			return false, errors.New("text recovery snapshot exceeds its size limit")
		}
		if recoveryPathAllowed(root, draft.Path) && utf8.ValidString(draft.Content) && (draft.Detached || draft.Revision != "") {
			accepted = append(accepted, draft)
		}
	}

	s.ws.mu.Lock()
	defer s.ws.mu.Unlock()
	state := &s.ws.draftRecovery
	if root != s.ws.root || lease != state.lease || sequence <= state.sequence {
		return false, nil
	}
	state.drafts = accepted
	state.sequence = sequence
	return len(accepted) == len(drafts), nil
}

// DraftReview lets the native close dialog detect a changed snapshot without
// copying draft contents or disclosing file names.
type DraftReview struct {
	Count      int
	generation uint64
	serial     uint64
	sequence   uint64
}

// ReviewDrafts includes the workspace and renderer identity because sequence
// numbers start over when a renderer reattaches.
func ReviewDrafts(ws *Service) DraftReview {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	state := &ws.draftRecovery
	if len(state.drafts) == 0 {
		return DraftReview{}
	}
	return DraftReview{Count: len(state.drafts), generation: ws.rootGeneration, serial: state.serial, sequence: state.sequence}
}

// HasRecoveryDrafts is used by the native shutdown guard, not the bridge.
func HasRecoveryDrafts(ws *Service) bool {
	return ReviewDrafts(ws).Count != 0
}

func recoveryPathAllowed(root, rel string) bool {
	if rel == "" || strings.ContainsAny(rel, "\x00:\\") || filepath.IsAbs(rel) || protectedRecoveryPath(root) {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." || protectedRecoveryPath(part) {
			return false
		}
	}
	entry, err := paths.ResolveEntry(root, rel)
	if errors.Is(err, os.ErrNotExist) {
		return true // the recovered text can still be opened as a detached draft
	}
	if err != nil {
		return false
	}
	info, err := os.Lstat(entry)
	return errors.Is(err, os.ErrNotExist) || err == nil && info.Mode().IsRegular()
}

func protectedRecoveryPath(path string) bool {
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		name := strings.ToLower(strings.TrimRight(part, ". "))
		switch name {
		case ".novera", ".git", ".hg", ".svn", ".ssh", ".aws", ".gnupg", ".kube", ".netrc", "_netrc", ".npmrc", ".pypirc", ".git-credentials", ".envrc", "credentials", "secrets", "id_rsa", "id_dsa", "id_ed25519", "id_ecdsa":
			return true
		}
		switch filepath.Ext(name) {
		case ".env", ".pem", ".key", ".p12", ".pfx", ".ppk", ".jks", ".kdbx":
			return true
		}
		if strings.HasPrefix(name, ".env.") || strings.HasPrefix(name, "credentials.") || strings.HasPrefix(name, "secrets.") || strings.HasPrefix(name, "service-account.") {
			return true
		}
		if i := strings.LastIndexByte(name, '~'); i >= 0 && i+1 < len(name) && name[i+1] >= '0' && name[i+1] <= '9' {
			return true
		}
	}
	return false
}
