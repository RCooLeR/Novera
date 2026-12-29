// Package db is the Wails service for database connections and read-only
// querying. Connection profiles persist as non-secret JSON; passwords live ONLY
// in the encrypted secret store (never in the profile file or returned to the
// UI). User queries pass through sqlguard and a read-only SQLite connection.
// Network profiles support connection tests while query support is disabled.
package db

import (
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	defaultRowLimit     = 1000
	maxRowLimit         = 5000
	queryTimeout        = 30 * time.Second
	connectTimeout      = 10 * time.Second
	maxProfilesSize     = 4 << 20
	maxProfiles         = 10_000
	maxProfileField     = 32 << 10
	maxDBPassword       = 1 << 20
	maxQueryColumns     = 256
	maxQueryCellBytes   = 1 << 20
	maxQueryResultBytes = int64(8 << 20)
	// Bound wire allocations before database/sql can apply the row/cell limits.
	// Leave room above the result budget for PostgreSQL's text/binary encoding.
	maxPostgresMessageBytes  = 16 << 20
	maxQueryColumnNameBytes  = 4 << 10
	maxMetadataObjects       = 10_000
	maxMetadataColumns       = 4_096
	maxMetadataFieldBytes    = 4 << 10
	maxMetadataBytes         = int64(4 << 20)
	defaultTablePreviewLimit = 100
)

const (
	queryTruncatedRows  = "row_limit"
	queryTruncatedBytes = "byte_limit"
	queryTruncatedValue = "value_limit"
)

// Profile is a saved connection. Password is input-only (json omitempty) and is
// never persisted or returned — it is moved into the secret store on save.
type Profile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"` // sqlite | postgres | mysql
	File           string `json:"file"` // sqlite
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Database       string `json:"database"`
	User           string `json:"user"`
	SSLMode        string `json:"sslMode"`                  // transport mode for postgres + mysql; empty = secure-by-default (see resolveTLS)
	SecretRef      string `json:"secretRef"`                // output-only backend-owned profile/scope handle; caller input is ignored
	Password       string `json:"password,omitempty"`       // input only — never persisted
	RemovePassword bool   `json:"removePassword,omitempty"` // input only, cleared before persistence
}

// TestResult reports a connectivity check.
type TestResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// ProfileCredentialStatus is a fail-closed, non-secret description of whether
// the credential referenced by a profile can actually be used. The renderer
// must not infer this from SecretRef alone: a retained ref may be quarantined
// legacy evidence, missing, or unreadable while the encrypted store is ill.
type ProfileCredentialStatus struct {
	ProfileID string `json:"profileId"`
	SecretRef string `json:"secretRef"` // non-secret correlation handle already present on Profile
	Status    string `json:"status"`    // none | verified | quarantined | unavailable
}

// SaveProfileResult preserves the backend-issued identity even when the
// profile replacement was published but directory finalization failed. A
// non-empty FinalizationWarning means the visible state is forward-committed,
// but durability is uncertain and further mutations are blocked.
type SaveProfileResult struct {
	Profile             Profile `json:"profile"`
	FinalizationWarning string  `json:"finalizationWarning"`
}

// DeleteProfileResult distinguishes a forward-committed deletion from an
// ordinary pre-publication failure without exposing credential material.
type DeleteProfileResult struct {
	Deleted             bool   `json:"deleted"`
	FinalizationWarning string `json:"finalizationWarning"`
}

// Table is a schema object listed for a connection.
type Table struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	Type   string `json:"type"`
}

// Column describes one column of a table.
type Column struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
}

// QueryResult is a read-only query's columns + stringified rows. Nulls is a mask
// parallel to Rows marking which cells were SQL NULL, so the UI can distinguish a
// real NULL from the literal text "NULL" out-of-band (not by string compare).
type QueryResult struct {
	Columns   []string   `json:"columns"`
	Rows      [][]string `json:"rows"`
	Nulls     [][]bool   `json:"nulls"`
	Binary    [][]bool   `json:"binary,omitempty"`  // true for binary values shown as hexadecimal
	Clipped   [][]bool   `json:"clipped,omitempty"` // true for a retained cell prefix
	RowCount  int        `json:"rowCount"`
	Truncated bool       `json:"truncated"`
	// TruncationReason identifies the row, serialized byte, or value limit.
	// Clipped cells retain a prefix. SQLite can also stop before a full row.
	TruncationReason string `json:"truncationReason"`
	ElapsedMs        int64  `json:"elapsedMs"`
}

// Service is the bound Wails db service.
type Service struct {
	mu       sync.Mutex
	path     string
	profiles []Profile
	secrets  SecretStore
	loadErr  string // non-empty if the profiles file was corrupt; surfaced to the UI
	// writeAtomic is an injectable persistence seam for deterministic tests of
	// the narrow post-publication/finalization failure window.
	writeAtomic func(path string, data []byte, perm os.FileMode) error
}

// New constructs the db service, loading saved profiles.
func New(sec SecretStore) *Service {
	s := &Service{path: filepath.Join(configDir(), "Novera", "db-profiles.json"), secrets: sec, profiles: []Profile{}}
	s.load()
	return s
}

// configDir resolves a stable, absolute per-user config directory, falling back
// to a temp dir (logged) rather than returning "" — which would yield a
// CWD-relative path that silently moves with the process working directory.
func configDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return dir
	}
	if dir, err := os.UserHomeDir(); err == nil && dir != "" {
		return dir
	}
	dir := os.TempDir()
	log.Printf("db: no config/home dir available, falling back to %s", dir)
	return dir
}
