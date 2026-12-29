// Package agent implements assistant "Agent mode": a tool-calling loop over an
// OpenAI-compatible chat endpoint. The model can call a small, curated set of
// workspace tools; read tools run automatically, mutating tools are gated
// behind explicit user approval (permission control). Each step is streamed to
// the frontend as an "agent:event".
package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"novera/internal/artifacts"
	"novera/internal/db"
	"novera/internal/gitsvc"
	"novera/internal/jobs"
	"novera/internal/netsafe"
	"novera/internal/settings"
	"novera/internal/workspace"
)

const (
	EventName = "agent:event"
	// continueWait is how long a checkpoint waits for the user's keep-going/stop
	// decision before defaulting to stop (so an abandoned run can't live forever).
	continueWait    = 10 * time.Minute
	approvalTimeout = 5 * time.Minute
	httpToolTimeout = 30 * time.Second

	httpToolMaxURLBytes         = 8192
	httpToolMaxBodyBytes        = 64 * 1024
	httpToolMaxResponseBytes    = 128 * 1024
	httpToolMaxHeaders          = 30
	httpToolMaxHeaderValueBytes = 4096
	maxConversationMessages     = 240
	resetShutdownTimeout        = 10 * time.Second
)

// SecretReader resolves an API key ref.
type SecretReader interface {
	Get(ref string) (string, bool)
}

type checkedSecretReader interface {
	GetChecked(ref string) (value string, found bool, err error)
}

// SettingsReader is the immutable snapshot source needed by an agent run.
// settings.Service satisfies it; the narrow interface also makes lifecycle and
// transport policy testable without touching a user's settings file.
type SettingsReader interface {
	Load() settings.Settings
}

// runLease is both the single-run admission barrier and the cancellation
// handshake. The entry remains in Service.runs until the goroutine's last
// defer, after terminal bookkeeping. sessionBefore makes cancellation
// transactional for the backend transcript: a partial canceled turn is never
// inherited by the next run.
type runLease struct {
	workspace       agentWorkspace
	cancel          context.CancelFunc
	done            chan struct{}
	sessionID       int
	sessionBefore   []wireMsg
	taskID          string
	cancelRequested bool
	finishing       bool
	contextlessMu   sync.Mutex
	nextEventSeq    uint64
}

type pendingRunStop struct {
	runID  string
	cancel context.CancelFunc
	done   <-chan struct{}
}

// ErrAgentShuttingDown is returned when Start races or follows the irreversible
// application-shutdown barrier.
var ErrAgentShuttingDown = errors.New("agent service is shutting down")

// Service is the bound Wails agent service.
type Service struct {
	settings  SettingsReader
	secrets   SecretReader
	ws        *workspace.Service
	git       *gitsvc.Service
	db        *db.Service
	http      *http.Client
	audit     *auditLog
	debug     *agentDebugLog
	rollback  *rollbackJournal
	jobs      *jobs.Service
	artifacts *artifacts.Service

	mu                    sync.Mutex
	runs                  map[string]*runLease
	approvals             map[string]chan bool
	approvalDigests       map[string]string
	approvalExpirations   map[string]time.Time
	seq                   int
	session               []wireMsg
	taskID                string
	pausedTasks           map[string][]wireMsg
	sessionWorkspace      agentWorkspace
	sessionID             int
	startAttempts         int
	startAttemptsDone     chan struct{}
	transitionSeq         uint64
	transitionToken       string
	transitionSession     []wireMsg
	transitionSnapshotSet bool
	shutdownTimeout       time.Duration
	shuttingDown          bool
	shutdownOnce          sync.Once
	shutdownErr           error
	eventSink             func(agentEvent) // deterministic tests; production uses Wails
	commandStarted        func()           // deterministic process-tree lifecycle tests

	toolset       map[string]tool
	toolOrder     []string          // stable order for a reproducible, cache-friendly wire payload
	toolCanonical map[string]string // normalized name -> canonical tool name
}

// New constructs the agent service.
func New(set SettingsReader, sec SecretReader, ws *workspace.Service, git *gitsvc.Service, database *db.Service, jobsSvc *jobs.Service, artSvc *artifacts.Service) *Service {
	s := &Service{
		settings:  set,
		secrets:   sec,
		ws:        ws,
		git:       git,
		db:        database,
		jobs:      jobsSvc,
		artifacts: artSvc,
		http: &http.Client{
			Transport: netsafe.NewTransport(),
			// Refuse cross-origin redirects: the completion body carries workspace
			// context/tool output, and credentials must not follow a host or scheme
			// change (especially an HTTPS-to-HTTP downgrade).
			CheckRedirect: netsafe.RedirectPolicy(5),
		},
		audit:               newAuditLog(),
		debug:               newAgentDebugLog(),
		rollback:            newRollbackJournal(),
		runs:                map[string]*runLease{},
		approvals:           map[string]chan bool{},
		approvalDigests:     map[string]string{},
		approvalExpirations: map[string]time.Time{},
		shutdownTimeout:     resetShutdownTimeout,
	}
	s.toolset, s.toolOrder = s.buildTools()
	s.toolCanonical = make(map[string]string, len(s.toolOrder))
	for _, name := range s.toolOrder {
		s.toolCanonical[normalizeToolName(name)] = name
	}
	return s
}

// ServiceShutdown permanently closes Agent admission, cancels every active
// run, and waits for both admitted runs and Start calls still resolving
// settings or secrets. Wails calls this hook synchronously during application
// shutdown. The bounded wait prevents a context-free legacy tool or broken
// settings backend from hanging application exit forever.
func (s *Service) ServiceShutdown() error {
	if s == nil {
		return nil
	}
	s.shutdownOnce.Do(func() {
		s.shutdownErr = s.shutdown()
	})
	return s.shutdownErr
}

func (s *Service) shutdown() error {
	s.mu.Lock()
	s.shuttingDown = true
	pendingStarts := s.startAttempts
	startDone := s.startAttemptsDone
	stops := make([]pendingRunStop, 0, len(s.runs))
	for runID, lease := range s.runs {
		var cancel context.CancelFunc
		if !lease.finishing {
			lease.cancelRequested = true
			if lease.sessionID == s.sessionID {
				s.session = cloneWireMessages(lease.sessionBefore)
			}
			cancel = lease.cancel
		}
		stops = append(stops, pendingRunStop{runID: runID, cancel: cancel, done: lease.done})
	}
	timeout := s.shutdownTimeout
	if timeout <= 0 {
		timeout = resetShutdownTimeout
	}
	s.mu.Unlock()

	for _, stop := range stops {
		if stop.cancel != nil {
			stop.cancel()
		}
	}

	// Cancellation is synchronous. Once every waiter can observe it, remove all
	// approval registrations so a late renderer decision cannot be accepted
	// while shutdown is draining the owning run.
	s.mu.Lock()
	for callID := range s.approvals {
		delete(s.approvals, callID)
		delete(s.approvalDigests, callID)
		delete(s.approvalExpirations, callID)
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if startDone != nil {
		select {
		case <-startDone:
		case <-ctx.Done():
			return fmt.Errorf("agent shutdown timed out after %s waiting for %d pending Start call(s)", timeout, pendingStarts)
		}
	}
	for _, stop := range stops {
		if stop.done == nil {
			continue
		}
		select {
		case <-stop.done:
		case <-ctx.Done():
			return fmt.Errorf("agent shutdown timed out after %s waiting for run %q", timeout, stop.runID)
		}
	}
	return nil
}

// Start kicks off an agent run for the prompt and returns the run id.
func (s *Service) Start(prompt string) (string, error) {
	return s.StartTask("", prompt)
}

// StartTask admits a turn only for the selected task. A delayed request must
// never become a prompt in the task selected after it was submitted.
func (s *Service) StartTask(taskID, prompt string) (string, error) {
	if err := validateAgentPrompt(prompt); err != nil {
		return "", err
	}
	// Register the admission attempt before any settings/secret I/O. Reset can
	// then invalidate its captured session epoch even while Load/Get is blocked;
	// the final locked admission check makes the stale attempt fail without ever
	// acquiring a run lease against a newly switched workspace.
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		return "", ErrAgentShuttingDown
	}
	if s.transitionToken != "" {
		s.mu.Unlock()
		return "", errors.New("Agent cannot start while a workspace transition is in progress.")
	}
	if taskID != s.taskID {
		s.mu.Unlock()
		return "", errTaskChanged
	}
	startSessionID := s.sessionID
	if s.startAttempts == 0 {
		s.startAttemptsDone = make(chan struct{})
	}
	s.startAttempts++
	s.mu.Unlock()
	defer s.finishStartAttempt()

	folder, err := trustedAgentWorkspace(s.ws)
	if err != nil {
		return "", err
	}
	appSettings, err := settings.LoadForProvider(s.settings)
	if err != nil {
		return "", err
	}
	cfg := appSettings.LLM
	if strings.TrimSpace(cfg.BaseURL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", errors.New("Configure an LLM provider and model in the Assistant settings first.")
	}
	if err := netsafe.ValidateEndpoint(cfg.BaseURL); err != nil {
		return "", err
	}
	// The settings service owns and origin-binds APIKeyRef. Resolve that exact
	// backend-issued handle, then reject plaintext remote transport before a run
	// is admitted. run() receives the same immutable settings/key snapshot so a
	// concurrent settings edit cannot swap the validated endpoint or credential.
	key := ""
	if cfg.APIKeyRef != "" {
		expected, err := settings.ExpectedLLMAPIKeyRef(cfg)
		if err != nil || strings.TrimSpace(cfg.APIKeyRef) != expected {
			return "", errors.New("The configured LLM credential is pending safe provider-origin migration. Save the API key again in Assistant settings.")
		}
		if s.secrets == nil {
			return "", errors.New("The configured LLM credential is unavailable. Save the API key again in Assistant settings.")
		}
		if checked, ok := s.secrets.(checkedSecretReader); ok {
			var found bool
			var err error
			key, found, err = checked.GetChecked(cfg.APIKeyRef)
			if err != nil {
				return "", fmt.Errorf("read configured LLM credential: %w", err)
			}
			if !found {
				return "", errors.New("The configured LLM credential is missing. Save the API key again in Assistant settings.")
			}
		} else {
			var found bool
			key, found = s.secrets.Get(cfg.APIKeyRef)
			if !found {
				return "", errors.New("The configured LLM credential is missing. Save the API key again in Assistant settings.")
			}
		}
	}
	if err := netsafe.ValidateCredentialTransport(cfg.BaseURL, key); err != nil {
		return "", err
	}
	// Cancel-only context: the run isn't bounded by a fixed wall clock — the
	// user gates it at each step checkpoint and via Cancel. Each LLM call is
	// individually time-bounded inside run().
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		cancel()
		return "", ErrAgentShuttingDown
	}
	if startSessionID != s.sessionID || s.transitionToken != "" {
		s.mu.Unlock()
		cancel()
		return "", errors.New("Agent start was canceled by a conversation or workspace reset.")
	}
	// Only one run at a time. Beyond keeping the sequential approval/tool loop
	// unambiguous, this map entry is the lifecycle lease retained until the old
	// provider/tool work and terminal bookkeeping have fully returned.
	if len(s.runs) > 0 {
		s.mu.Unlock()
		cancel()
		return "", errors.New("An agent run is already in progress. Stop it before starting another.")
	}
	if current, err := trustedAgentWorkspace(s.ws); err != nil || current != folder {
		s.mu.Unlock()
		cancel()
		return "", workspace.ErrWorkspaceChanged
	}
	if s.sessionWorkspace.root != "" && s.sessionWorkspace != folder {
		s.session = nil
		s.pausedTasks = nil
	}
	s.sessionWorkspace = folder
	s.seq++
	id := fmt.Sprintf("run-%d", s.seq)
	sessionID := startSessionID
	sessionBefore := cloneWireMessages(s.session)
	userMsg := wireMsg{Role: "user", Content: prompt}
	s.session = trimConversationMessages(append(s.session, cloneWireMsg(userMsg)))
	s.runs[id] = &runLease{workspace: folder, taskID: taskID, cancel: cancel, done: make(chan struct{}), sessionID: sessionID, sessionBefore: sessionBefore}
	session := cloneWireMessages(s.session)
	s.mu.Unlock()
	// Mirror the run into the jobs ledger so it appears in the Jobs panel and can
	// be cancelled there too (the cancel hook is this run's context cancel).
	jobID := jobs.Start(s.jobs, "agent", "Agent task", func() { s.requestCancel(id) })
	go s.run(ctx, id, jobID, prompt, sessionID, session, appSettings, key)
	return id, nil
}

func (s *Service) finishStartAttempt() {
	s.mu.Lock()
	s.startAttempts--
	if s.startAttempts < 0 {
		s.mu.Unlock()
		panic("agent: negative pending Start count")
	}
	if s.startAttempts == 0 {
		if done := s.startAttemptsDone; done != nil {
			close(done)
		}
		s.startAttemptsDone = nil
	}
	s.mu.Unlock()
}

// AuditLog returns recent agent tool-action records (newest first) — the durable
// approval/audit surface. A limit <= 0 returns all retained entries.
func (s *Service) AuditLog(limit int) ([]AuditEntry, error) {
	return s.audit.entries(limit)
}

// Cancel signals a run to stop. The run finalizer retains and releases the
// active-run lease only after in-flight work has actually returned.
func (s *Service) Cancel(runID string) {
	s.requestCancel(runID)
}

func (s *Service) requestCancel(runID string) {
	s.mu.Lock()
	lease := s.runs[runID]
	if lease == nil || lease.finishing {
		s.mu.Unlock()
		return
	}
	lease.cancelRequested = true
	if lease.sessionID == s.sessionID {
		s.session = cloneWireMessages(lease.sessionBefore)
	}
	cancel := lease.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	// A context-free tool cannot observe ctx. Synchronizing with its dispatch
	// gate guarantees that Cancel either wins before it starts, or does not
	// return until that already-started invocation has finished.
	lease.contextlessMu.Lock()
	lease.contextlessMu.Unlock()
}
