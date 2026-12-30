// Package artifacts is a lightweight registry of generated outputs (reports,
// charts, SQL, datasets, chat answers, …). Content lives as ordinary files in
// the workspace; this package stores sidecar metadata — kind, title, lineage
// (the source files it derived from), and timestamps — in
// <workspace>/.novera/artifacts.json, and computes staleness (a source changed
// since the artifact was produced) and missing-file status on read.
package artifacts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"novera/internal/paths"
)

// EventChanged is emitted (no payload) when the artifact set changes so the UI
// can refresh.
const EventChanged = "artifacts:changed"

const (
	registryVersion           = 1
	registryLastGoodSuffix    = ".last-good"
	maxRegistryBytes          = 16 << 20
	maxRegistryArtifacts      = 2000
	maxArtifactFieldBytes     = 32 << 10
	maxArtifactNoteBytes      = 1 << 20
	maxArtifactSources        = 256
	maxRegistrySources        = 1000
	maxArtifactPathBytes      = 4096
	maxArtifactPathComponents = 64
	maxArtifactTextBytes      = 2 << 20
)

var (
	ErrRegistryCorrupt          = errors.New("artifact registry is corrupt")
	ErrRegistryConcurrentChange = errors.New("artifact registry changed concurrently")
	ErrRegistryUnsafePath       = errors.New("artifact registry path uses a symbolic link or reparse point")
)

// Workspace is the slice of the workspace service this package needs.
type Workspace interface {
	Root() string
}

// Artifact is one registered output. Stale/Missing are computed on read and not
// authoritative when persisted.
type Artifact struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"` // report | chart | sql | dataset | answer | comparison | notebook | file
	Title     string   `json:"title"`
	Path      string   `json:"path"` // workspace-relative content file
	Tool      string   `json:"tool"` // what produced it (agent tool / feature)
	Note      string   `json:"note"`
	Sources   []string `json:"sources"` // workspace-relative inputs it derived from (lineage)
	CreatedAt int64    `json:"createdAt"`
	UpdatedAt int64    `json:"updatedAt"`
	Archived  bool     `json:"archived"`

	Stale   bool `json:"stale"`   // a source is newer than the artifact (recomputed on read)
	Missing bool `json:"missing"` // the content file no longer exists (recomputed on read)
}

type registryEnvelope struct {
	Version   int        `json:"version"`
	Artifacts []Artifact `json:"artifacts"`
}

type registryState struct {
	path      string
	artifacts []Artifact
	raw       []byte
	exists    bool
}

// RegistryCorruptionError identifies the exact evidence file and, when one is
// available and verified, a last-known-good copy. Neither file is moved,
// deleted, or restored automatically; every mutation remains blocked until a
// deliberate recovery action occurs outside this service.
type RegistryCorruptionError struct {
	Path              string
	LastKnownGoodPath string
	Cause             error
}

func (e *RegistryCorruptionError) Error() string {
	hint := "no verified last-known-good copy is available"
	if e.LastKnownGoodPath != "" {
		hint = fmt.Sprintf("verified last-known-good copy: %q", e.LastKnownGoodPath)
	}
	return fmt.Sprintf("artifact registry %q cannot be safely loaded (%v); mutations are blocked and the evidence was left unchanged; %s; inspect and restore deliberately before retrying", e.Path, e.Cause, hint)
}

func (e *RegistryCorruptionError) Unwrap() error { return e.Cause }
func (e *RegistryCorruptionError) Is(target error) bool {
	return target == ErrRegistryCorrupt
}

// Service is the bound Wails artifacts registry.
type Service struct {
	mu            sync.Mutex
	statusMu      sync.Mutex
	ws            Workspace
	writeRegistry func(string, []byte) error
}

// New constructs the artifacts service over a workspace.
func New(ws Workspace) *Service {
	return &Service{ws: ws, writeRegistry: atomicWriteRegistry}
}

// --- bound API ---

// ListArtifacts returns all registered artifacts (newest first) with freshness
// computed.
func (s *Service) ListArtifacts() ([]Artifact, error) {
	// Admit one bounded scan rather than multiplying untrusted filesystem work
	// when several renderer refreshes arrive together.
	if !s.statusMu.TryLock() {
		return nil, ErrStatusScanBusy
	}
	defer s.statusMu.Unlock()
	list, status, err := s.loadForStatus()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if err := status.inspect(&list[i]); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].UpdatedAt > list[j].UpdatedAt })
	if status.changed() {
		return nil, ErrRegistryConcurrentChange
	}
	return list, nil
}

// GetArtifact returns one artifact by id.
func (s *Service) GetArtifact(id string) (Artifact, error) {
	if !s.statusMu.TryLock() {
		return Artifact{}, ErrStatusScanBusy
	}
	defer s.statusMu.Unlock()
	list, status, err := s.loadForStatus()
	if err != nil {
		return Artifact{}, err
	}
	for _, a := range list {
		if a.ID == id {
			if err := status.inspect(&a); err != nil {
				return Artifact{}, err
			}
			return a, nil
		}
	}
	return Artifact{}, fmt.Errorf("artifact %q not found", id)
}

// CreateArtifact registers an existing workspace file as an artifact. If an
// active artifact already points at the same path it is updated in place rather
// than duplicated (so re-running a producer refreshes lineage/timestamp).
func (s *Service) CreateArtifact(a Artifact) (Artifact, error) {
	if err := validateArtifactStrings(a); err != nil {
		return Artifact{}, err
	}
	a.Kind = strings.TrimSpace(a.Kind)
	a.Title = strings.TrimSpace(a.Title)
	a.Path = strings.TrimSpace(a.Path)
	if a.Kind == "" {
		a.Kind = "file"
	}
	if a.Path == "" {
		return Artifact{}, errors.New("an artifact path is required")
	}
	root := s.ws.Root()
	abs, err := paths.Resolve(root, a.Path)
	if err != nil {
		return Artifact{}, err
	}
	if _, err := os.Stat(abs); err != nil {
		return Artifact{}, fmt.Errorf("artifact file %q does not exist", a.Path)
	}
	if a.Title == "" {
		a.Title = filepath.Base(a.Path)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return Artifact{}, err
	}
	list := state.artifacts
	now := nowMs()
	for i := range list {
		if list[i].Path == a.Path && !list[i].Archived {
			list[i].Kind = a.Kind
			list[i].Title = a.Title
			list[i].Tool = a.Tool
			list[i].Note = a.Note
			list[i].Sources = a.Sources
			list[i].UpdatedAt = now
			if err := s.saveLocked(list, state); err != nil {
				return Artifact{}, err
			}
			s.emit()
			return list[i], nil
		}
	}
	id, err := newID()
	if err != nil {
		return Artifact{}, err
	}
	a.ID = id
	a.CreatedAt = now
	a.UpdatedAt = now
	a.Archived = false
	list = append(list, a)
	if err := s.saveLocked(list, state); err != nil {
		return Artifact{}, err
	}
	s.emit()
	return a, nil
}

// SetArchived archives or restores an artifact (its content file is untouched).
func (s *Service) SetArchived(id string, archived bool) error {
	return s.mutate(id, func(a *Artifact) { a.Archived = archived; a.UpdatedAt = nowMs() })
}

// DeleteArtifact removes the registry entry. The content file is intentionally
// left on disk — deleting user files is the file tree's job, not this registry's.
func (s *Service) DeleteArtifact(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	list := state.artifacts
	kept := list[:0]
	found := false
	for _, a := range list {
		if a.ID == id {
			found = true
			continue
		}
		kept = append(kept, a)
	}
	if !found {
		return fmt.Errorf("artifact %q not found", id)
	}
	if err := s.saveLocked(kept, state); err != nil {
		return err
	}
	s.emit()
	return nil
}

func (s *Service) mutate(id string, fn func(*Artifact)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	list := state.artifacts
	for i := range list {
		if list[i].ID == id {
			fn(&list[i])
			if err := s.saveLocked(list, state); err != nil {
				return err
			}
			s.emit()
			return nil
		}
	}
	return fmt.Errorf("artifact %q not found", id)
}

func (s *Service) emit() {
	if app := application.Get(); app != nil {
		app.Event.Emit(EventChanged, nil)
	}
}

func newID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func nowMs() int64 { return time.Now().UnixMilli() }
