package agent

import (
	"context"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func (s *Service) emit(ev agentEvent) {
	if s.eventSink != nil {
		s.eventSink(ev)
		return
	}
	if app := application.Get(); app != nil {
		app.Event.Emit(EventName, ev)
	}
}

// emitActive assigns a per-run sequence while linearizing admission with
// Cancel. Wails may deliver events on different goroutines and out of order;
// the frontend uses Seq to restore this authoritative backend order. Never hold
// the lifecycle mutex while calling the external event dispatcher.
func (s *Service) emitActive(runID string, ev agentEvent) bool {
	return s.emitRunEvent(runID, ev, nil)
}

// A file receipt contains the reviewed paths and undo ID, never file
// content. It may survive cancellation only in its original workspace.
func (s *Service) emitFileReceipt(ev agentEvent) {
	workspace, err := trustedAgentWorkspace(s.ws)
	if err == nil {
		s.emitRunEvent(ev.RunID, ev, &workspace)
	}
}

func (s *Service) emitRunEvent(runID string, ev agentEvent, receipt *agentWorkspace) bool {
	s.mu.Lock()
	lease := s.runs[runID]
	if lease == nil || lease.finishing || (receipt == nil && lease.cancelRequested) || (receipt != nil && lease.workspace != *receipt) {
		s.mu.Unlock()
		return false
	}
	lease.nextEventSeq++
	ev.Seq = lease.nextEventSeq
	ev.TaskID = lease.taskID
	if ev.Type == "done" || ev.Type == "error" {
		lease.finishing = true
	}
	s.mu.Unlock()
	s.emit(ev)
	return true
}

// emitTerminal is the cancellation/panic counterpart to emitActive. A canceled
// lease suppresses ordinary late output but must still receive exactly ordered
// terminal state so the renderer can drain its sequence buffer and settle UI.
func (s *Service) emitTerminal(runID string, ev agentEvent) bool {
	s.mu.Lock()
	lease := s.runs[runID]
	if lease == nil || lease.finishing {
		s.mu.Unlock()
		return false
	}
	lease.nextEventSeq++
	ev.Seq = lease.nextEventSeq
	ev.TaskID = lease.taskID
	if ev.Text == "Run cancelled." || lease.cancelRequested {
		ev.Canceled = true
	}
	if lease.cancelRequested {
		ev.RolledBack = true
	}
	lease.finishing = true
	s.mu.Unlock()
	s.emit(ev)
	return true
}

// emitErrorOrCancellation keeps renderer terminal state total when Jobs.Cancel
// wins the small race immediately before an ordinary run error is emitted.
func (s *Service) emitErrorOrCancellation(runID, text string) bool {
	if s.emitActive(runID, agentEvent{RunID: runID, Type: "error", Text: text}) {
		return true
	}
	return s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
}

func (s *Service) runCanceled(runID string, ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	s.mu.Lock()
	lease := s.runs[runID]
	canceled := lease == nil || lease.cancelRequested
	s.mu.Unlock()
	if canceled {
		return true
	}
	// Recheck between provider calls, before tool dispatch and before a tool
	// result can enter the transcript, even if a caller skipped the UI reset.
	if current, err := trustedAgentWorkspace(s.ws); err != nil || current != lease.workspace {
		s.requestCancel(runID)
		return true
	}
	return false
}

// beginContextlessDispatch returns with the run's contextless gate locked.
// requestCancel marks cancellation under s.mu before waiting for this gate, so
// there is a total order: either cancellation prevents dispatch, or cancellation
// waits until the invocation that already won this gate returns.
func (s *Service) beginContextlessDispatch(runID string, ctx context.Context) (*runLease, bool) {
	s.mu.Lock()
	lease := s.runs[runID]
	s.mu.Unlock()
	if lease == nil {
		return nil, false
	}
	lease.contextlessMu.Lock()
	s.mu.Lock()
	current := s.runs[runID]
	canceled := current != lease || lease.cancelRequested || ctx.Err() != nil
	s.mu.Unlock()
	if canceled {
		lease.contextlessMu.Unlock()
		return nil, false
	}
	return lease, true
}

// --- wire types ---

type agentEvent struct {
	TaskID       string     `json:"taskId,omitempty"`
	RunID        string     `json:"runId"`
	Seq          uint64     `json:"seq"`
	Type         string     `json:"type"`
	Canceled     bool       `json:"canceled,omitempty"`
	RolledBack   bool       `json:"rolledBack,omitempty"`
	Text         string     `json:"text,omitempty"`
	CallID       string     `json:"callId,omitempty"`
	Tool         string     `json:"tool,omitempty"`
	Args         string     `json:"args,omitempty"`
	Intent       string     `json:"intent,omitempty"`
	IntentDigest string     `json:"intentDigest,omitempty"`
	ExpiresAt    string     `json:"expiresAt,omitempty"`
	Outcome      string     `json:"outcome,omitempty"`
	Result       *string    `json:"result,omitempty"`
	Plan         []planStep `json:"plan,omitempty"`
}

// An empty file is a successful result. Only other event types omit result.
func toolResultEvent(runID, callID, name, output string) agentEvent {
	return toolOutcome(runID, callID, name, output, "success")
}

func toolOutcome(runID, callID, name, output, outcome string) agentEvent {
	return agentEvent{Outcome: outcome, RunID: runID, Type: "tool_result", CallID: callID, Tool: name, Result: &output}
}

// planStep is one entry of the agent's task plan, carried on "plan" events so
// the UI can show per-step status (todo / in_progress / done) instead of a bare
// numbered list.
type planStep struct {
	Title  string `json:"title"`
	Status string `json:"status"` // todo | in_progress | done
}
