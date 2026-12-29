// Package settings persists user/application preferences as JSON under the OS
// config directory (e.g. %AppData%/Novera on Windows). Secrets are NOT stored
// here — credential material lives in the dedicated secrets store so it never
// lands in plaintext config (a defect in the previous generation).
package settings

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxRecent             = 12
	maxSettingsBytes      = 1 << 20 // settings are small; bound hostile/corrupt input before JSON allocation
	maxWorkspacePathBytes = 32 << 10
	maxLLMBaseURLBytes    = 16 << 10
	maxLLMModelBytes      = 4 << 10
	maxSettingsLabelBytes = 1 << 10
)

const (
	DefaultLLMProvider = "ollama"
	DefaultLLMBaseURL  = "http://localhost:11434/v1"
	DefaultLLMModel    = "gemma4:12b-it-q8_0"
	legacyBadLLMModel  = "gemma4:12b-it-q_8_0"
)

// DefaultRequestTimeoutSec is the fallback per-request LLM timeout. It is
// generous on purpose: a local model's first call also pays model-load time,
// and agent completions are non-streaming (the whole answer must be generated
// before the request returns), so a large model on modest hardware can
// legitimately need many minutes.
const (
	DefaultRequestTimeoutSec = 1800
	MinRequestTimeoutSec     = 30
	MaxRequestTimeoutSec     = 21600 // six hours; matches the settings UI ceiling
)

const (
	// legacyLLMAPIKeyRef is the only unscoped credential reference emitted by
	// older Novera releases. It is recognized only as quarantined ownership for
	// explicit replacement or interrupted-replacement recovery; arbitrary refs
	// are deliberately never copied into LLM scope.
	legacyLLMAPIKeyRef = "llm.apikey"
	llmAPIKeyPrefix    = "llm.apikey.v1."
)

const (
	DefaultAgentMaxToolOutputChars = 6000
	DefaultAgentStepBatch          = 50
	DefaultAgentMaxTotalSteps      = 1000
	DefaultAgentHistoryWindow      = 8
	DefaultAgentCommandTimeoutSec  = 60
)

const (
	DefaultUIFontSize     = 13
	MinUIFontSize         = 10
	MaxUIFontSize         = 20
	DefaultEditorFontSize = 13
	MinEditorFontSize     = 9
	MaxEditorFontSize     = 28
	DefaultEditorTabSize  = 4
	MinEditorTabSize      = 1
	MaxEditorTabSize      = 8
)

// Editor holds editor-pane preferences mirrored into Monaco on the frontend.
type Editor struct {
	FontSize     int    `json:"fontSize"`
	TabSize      int    `json:"tabSize"`
	WordWrap     bool   `json:"wordWrap"`
	Minimap      bool   `json:"minimap"`
	Theme        string `json:"theme"` // monaco theme id
	FormatOnSave bool   `json:"formatOnSave"`
}

// Normalized keeps persisted editor numbers inside the same operational ranges
// exposed by the renderer. Missing zero values use defaults; hostile or manually
// edited outliers are clamped before they can reach Monaco.
func (e Editor) Normalized() Editor {
	if e.FontSize == 0 {
		e.FontSize = DefaultEditorFontSize
	}
	if e.FontSize < MinEditorFontSize {
		e.FontSize = MinEditorFontSize
	}
	if e.FontSize > MaxEditorFontSize {
		e.FontSize = MaxEditorFontSize
	}
	if e.TabSize == 0 {
		e.TabSize = DefaultEditorTabSize
	}
	if e.TabSize < MinEditorTabSize {
		e.TabSize = MinEditorTabSize
	}
	if e.TabSize > MaxEditorTabSize {
		e.TabSize = MaxEditorTabSize
	}
	return e
}

func normalizedUIFontSize(size int) int {
	if size == 0 {
		size = DefaultUIFontSize
	}
	if size < MinUIFontSize {
		return MinUIFontSize
	}
	if size > MaxUIFontSize {
		return MaxUIFontSize
	}
	return size
}

// LLM holds non-secret provider configuration. The API key itself is NEVER
// stored here — only a reference (APIKeyRef) into the dedicated secret store.
type LLM struct {
	Provider  string `json:"provider"` // "ollama" | "openai" | "custom"
	BaseURL   string `json:"baseURL"`
	Model     string `json:"model"`
	APIKeyRef string `json:"apiKeyRef"` // output-only backend-owned provider/origin handle; caller input is ignored
	// RequestTimeoutSec bounds a single LLM request (one agent completion, or
	// the whole Ask-mode stream). User-tunable because local-model latency
	// varies wildly with hardware. 0 means "use the default" — see RequestTimeout.
	RequestTimeoutSec int `json:"requestTimeoutSec"`
}

// Normalized fills missing LLM fields. The default model is local-Ollama only:
// custom/OpenAI profiles should stay explicit instead of inheriting a local tag.
func (l LLM) Normalized() LLM {
	if strings.TrimSpace(l.Provider) == "" {
		l.Provider = DefaultLLMProvider
	}
	if strings.TrimSpace(l.BaseURL) == "" && strings.EqualFold(l.Provider, DefaultLLMProvider) {
		l.BaseURL = DefaultLLMBaseURL
	}
	if strings.TrimSpace(l.Model) == "" && strings.EqualFold(l.Provider, DefaultLLMProvider) {
		l.Model = DefaultLLMModel
	}
	if strings.EqualFold(l.Provider, DefaultLLMProvider) && strings.TrimSpace(l.Model) == legacyBadLLMModel {
		l.Model = DefaultLLMModel
	}
	if l.RequestTimeoutSec == 0 || l.RequestTimeoutSec < MinRequestTimeoutSec || l.RequestTimeoutSec > MaxRequestTimeoutSec {
		l.RequestTimeoutSec = DefaultRequestTimeoutSec
	}
	return l
}

func (l LLM) validate() error {
	sec := l.RequestTimeoutSec
	if sec == 0 {
		return nil
	}
	if sec < MinRequestTimeoutSec || sec > MaxRequestTimeoutSec {
		return fmt.Errorf("request timeout must be 0 (default) or between %d and %d seconds", MinRequestTimeoutSec, MaxRequestTimeoutSec)
	}
	return nil
}

// Agent holds runtime controls for Agent mode. These are intentionally exposed:
// local LLMs vary wildly by model and hardware, so output/window/step budgets
// need to be adjustable without recompiling.
type Agent struct {
	MaxToolOutputChars  int `json:"maxToolOutputChars"`
	StepBatch           int `json:"stepBatch"`
	MaxTotalSteps       int `json:"maxTotalSteps"`
	HistoryWindowGroups int `json:"historyWindowGroups"`
	CommandTimeoutSec   int `json:"commandTimeoutSec"`
}

// RequestTimeout resolves the per-request LLM timeout through Normalized, which
// guarantees the seconds-to-duration conversion cannot overflow and remains
// within the documented operational range even for hostile persisted input.
func (l LLM) RequestTimeout() time.Duration {
	normalized := l.Normalized()
	return time.Duration(normalized.RequestTimeoutSec) * time.Second
}

// Normalized fills missing Agent fields and clamps user-edited values into
// operationally safe ranges.
func (a Agent) Normalized() Agent {
	if a.MaxToolOutputChars <= 0 {
		a.MaxToolOutputChars = DefaultAgentMaxToolOutputChars
	}
	if a.MaxToolOutputChars < 1000 {
		a.MaxToolOutputChars = 1000
	}
	if a.MaxToolOutputChars > 50000 {
		a.MaxToolOutputChars = 50000
	}
	if a.StepBatch <= 0 {
		a.StepBatch = DefaultAgentStepBatch
	}
	if a.StepBatch < 1 {
		a.StepBatch = 1
	}
	if a.StepBatch > 500 {
		a.StepBatch = 500
	}
	if a.MaxTotalSteps <= 0 {
		a.MaxTotalSteps = DefaultAgentMaxTotalSteps
	}
	if a.MaxTotalSteps < a.StepBatch {
		a.MaxTotalSteps = a.StepBatch
	}
	if a.MaxTotalSteps > 10000 {
		a.MaxTotalSteps = 10000
	}
	if a.HistoryWindowGroups <= 0 {
		a.HistoryWindowGroups = DefaultAgentHistoryWindow
	}
	if a.HistoryWindowGroups < 1 {
		a.HistoryWindowGroups = 1
	}
	if a.HistoryWindowGroups > 50 {
		a.HistoryWindowGroups = 50
	}
	if a.CommandTimeoutSec <= 0 {
		a.CommandTimeoutSec = DefaultAgentCommandTimeoutSec
	}
	if a.CommandTimeoutSec < 5 {
		a.CommandTimeoutSec = 5
	}
	if a.CommandTimeoutSec > 3600 {
		a.CommandTimeoutSec = 3600
	}
	return a
}

func (a Agent) CommandTimeout() time.Duration {
	n := a.Normalized()
	return time.Duration(n.CommandTimeoutSec) * time.Second
}

// Settings is the full persisted preference set.
type Settings struct {
	FormatVersion     int      `json:"formatVersion,omitempty"`
	DisableIndexCache bool     `json:"disableIndexCache,omitempty"`
	Theme             string   `json:"theme"` // app theme: "system" | "dark" | "light"
	LastWorkspace     string   `json:"lastWorkspace"`
	RecentWorkspaces  []string `json:"recentWorkspaces"`
	UIFontSize        int      `json:"uiFontSize"` // base font size for the app chrome (px)
	Editor            Editor   `json:"editor"`
	LLM               LLM      `json:"llm"`
	Agent             Agent    `json:"agent"`
}

// LLMAPIKeyStatus is a non-secret, backend-verified credential state for UI
// rendering. Presence of an opaque APIKeyRef alone is never treated as proof
// that a credential is usable.
type LLMAPIKeyStatus struct {
	ResetAvailable bool   `json:"resetAvailable,omitempty"`
	State          string `json:"state"`   // missing | verified | quarantined | unavailable
	Message        string `json:"message"` // actionable diagnostic for non-verified states
}

func defaults() Settings {
	return Settings{
		Theme:            "system",
		RecentWorkspaces: []string{},
		UIFontSize:       DefaultUIFontSize,
		Editor: Editor{
			FontSize: DefaultEditorFontSize,
			TabSize:  DefaultEditorTabSize,
			WordWrap: false,
			Minimap:  true,
			Theme:    "novera-dark",
		},
		LLM: LLM{
			Provider:          DefaultLLMProvider,
			BaseURL:           DefaultLLMBaseURL,
			Model:             DefaultLLMModel,
			RequestTimeoutSec: DefaultRequestTimeoutSec,
		},
		Agent: Agent{
			MaxToolOutputChars:  DefaultAgentMaxToolOutputChars,
			StepBatch:           DefaultAgentStepBatch,
			MaxTotalSteps:       DefaultAgentMaxTotalSteps,
			HistoryWindowGroups: DefaultAgentHistoryWindow,
			CommandTimeoutSec:   DefaultAgentCommandTimeoutSec,
		},
	}
}

// Service is the bound Wails service for settings.
type Service struct {
	mu              sync.Mutex
	path            string
	secrets         SecretStore
	loadErr         error // held until an explicit successful retry
	applyIndexCache func(bool)
}

// New constructs the settings service, resolving the on-disk config path.
func New(secrets SecretStore) *Service {
	return &Service{path: filepath.Join(configDir(), "Novera", "settings.json"), secrets: secrets}
}

// configDir resolves a stable, absolute per-user config directory. If neither
// the OS config dir nor the home dir is available it falls back to a temp dir
// (logged) rather than returning "" — which would produce a CWD-relative path
// whose location silently changes with the process working directory.
func configDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return dir
	}
	if dir, err := os.UserHomeDir(); err == nil && dir != "" {
		return dir
	}
	dir := os.TempDir()
	log.Printf("settings: no config/home dir available, falling back to %s", dir)
	return dir
}

// RememberWorkspace records path as the last-opened workspace and pushes it to
// the front of the recents list. An empty path returns to Welcome on the next
// launch without removing the closed folder from Recent.
func (s *Service) RememberWorkspace(path string) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out, _, deleteAfter := s.loadLocked()
	if s.loadErr != nil {
		return out, s.loadErr
	}
	out.LastWorkspace = path
	recents := make([]string, 0, maxRecent)
	if path != "" {
		recents = append(recents, path)
	}
	for _, r := range out.RecentWorkspaces {
		if r == "" || r == path {
			continue
		}
		recents = append(recents, r)
		if len(recents) >= maxRecent {
			break
		}
	}
	out.RecentWorkspaces = recents
	if err := s.saveLocked(out); err != nil {
		return out, err
	}
	if deleteAfter != "" && s.secrets != nil {
		if err := s.secrets.Delete(deleteAfter); err != nil {
			log.Printf("settings: could not delete migrated legacy LLM credential %q: %v", deleteAfter, err)
		}
	}
	return out, nil
}
