package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Approve resolves only a non-operation continuation checkpoint. Sensitive
// tool operations use ApproveIntent so the decision is bound to exact bytes.
func (s *Service) Approve(callID string, approved bool) error {
	return s.deliverApproval(callID, "", approved, false)
}

// ApproveIntent resolves a pending sensitive operation only when the renderer
// returns the digest of the exact canonical intent it displayed. Delivery,
// expiry checking, and removal are atomic, so a decision is one-use.
func (s *Service) ApproveIntent(callID, digest string, approved bool) error {
	return s.deliverApproval(callID, strings.ToLower(strings.TrimSpace(digest)), approved, true)
}

func (s *Service) deliverApproval(callID, digest string, approved, requireIntent bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := s.approvals[callID]
	if ch == nil {
		return errors.New("approval is no longer pending")
	}
	expectedDigest, hasIntent := s.approvalDigests[callID]
	if requireIntent != hasIntent {
		return errors.New("approval type does not match the pending request")
	}
	if hasIntent {
		if expiresAt := s.approvalExpirations[callID]; expiresAt.IsZero() || !time.Now().Before(expiresAt) {
			delete(s.approvals, callID)
			delete(s.approvalDigests, callID)
			delete(s.approvalExpirations, callID)
			return errors.New("approval intent has expired")
		}
		if !validApprovalDigest(digest, expectedDigest) {
			return errors.New("approval intent digest does not match")
		}
	}
	delete(s.approvals, callID)
	delete(s.approvalDigests, callID)
	delete(s.approvalExpirations, callID)
	select {
	case ch <- approved:
	default:
	}
	return nil
}

// awaitContinue pauses at a step checkpoint and asks the user whether to keep
// going. It reuses the approval channel plumbing: the frontend answers with
// Agent.Approve(callID, true) to continue or false to stop. Preserve the exact
// decision so cancellation cannot be misreported as a successful user stop.
func (s *Service) awaitContinue(ctx context.Context, runID string, steps int) gateDecision {
	callID := fmt.Sprintf("%s-continue-%d", runID, steps)
	decision := s.awaitGate(ctx, callID, continueWait, func() {
		s.emitActive(runID, agentEvent{RunID: runID, Type: "continue_request", CallID: callID, Text: fmt.Sprintf("%d", steps)})
	})
	if decision == gateCanceled {
		s.recordRunAction(auditAction{
			RunID: runID, CallID: callID, Tool: "continue_checkpoint",
			Decision: string(decision), Status: "canceled",
		})
	}
	return decision
}

func (s *Service) awaitApproval(ctx context.Context, runID, callID, tool, args string) (gateDecision, approvalIntentState, error) {
	expiresAt := time.Now().Add(approvalTimeout)
	intent, err := s.buildApprovalIntent(runID, callID, tool, args, expiresAt)
	if err != nil {
		return gateDenied, intent, err
	}
	decision := s.awaitIntentGate(ctx, callID, intent, func() {
		s.emitActive(runID, agentEvent{
			RunID: runID, Type: "approval_request", CallID: callID, Tool: tool, Args: args,
			Intent: intent.canonical, IntentDigest: intent.digest, ExpiresAt: intent.expiresAt.Format(time.RFC3339Nano),
		})
	})
	if decision == gateApproved {
		if err := s.validateApprovalIntent(intent); err != nil {
			return gateStale, intent, nil
		}
	}
	return decision, intent, nil
}

type gateDecision string

const (
	gateApproved gateDecision = "approved"
	gateDenied   gateDecision = "denied"
	gateCanceled gateDecision = "canceled"
	gateTimedOut gateDecision = "timed_out"
	gateStale    gateDecision = "stale"
)

func deniedToolOutput(decision gateDecision) string {
	switch decision {
	case gateDenied:
		return "The user denied this action."
	case gateCanceled:
		return "The action was not run because the agent run was canceled while waiting for approval."
	case gateTimedOut:
		return "The action was not run because approval timed out."
	case gateStale:
		return "The action was not run because the workspace or an affected resource changed after it was reviewed. Review the updated operation and approve it again."
	default:
		return "The action was not approved."
	}
}

// awaitGate registers a one-shot decision channel under callID, emits the
// request, then blocks until the user answers (via Approve), the run is
// cancelled, or timeout elapses. It is race-free with Approve: de-registration
// happens under the same lock Approve uses, so on timeout we either drain a
// decision Approve already buffered or guarantee Approve will find no entry and
// not send. Anything except gateApproved is fail-closed and does not run the
// gated tool.
func (s *Service) awaitGate(ctx context.Context, callID string, timeout time.Duration, emitReq func()) gateDecision {
	return s.awaitBoundGate(ctx, callID, timeout, "", time.Time{}, emitReq)
}

func (s *Service) awaitIntentGate(ctx context.Context, callID string, intent approvalIntentState, emitReq func()) gateDecision {
	timeout := time.Until(intent.expiresAt)
	if timeout <= 0 {
		return gateTimedOut
	}
	return s.awaitBoundGate(ctx, callID, timeout, intent.digest, intent.expiresAt, emitReq)
}

func (s *Service) awaitBoundGate(ctx context.Context, callID string, timeout time.Duration, digest string, expiresAt time.Time, emitReq func()) gateDecision {
	if ctx.Err() != nil {
		return gateCanceled
	}
	ch := make(chan bool, 1)
	s.mu.Lock()
	if s.approvalDigests == nil {
		s.approvalDigests = map[string]string{}
	}
	if s.approvalExpirations == nil {
		s.approvalExpirations = map[string]time.Time{}
	}
	s.approvals[callID] = ch
	if digest != "" {
		s.approvalDigests[callID] = digest
		s.approvalExpirations[callID] = expiresAt
	}
	s.mu.Unlock()
	// deregister removes our entry under the lock and reports whether Approve
	// had already removed it (i.e. has delivered, or is delivering, a decision).
	deregister := func() (deliveredByApprove bool) {
		s.mu.Lock()
		_, present := s.approvals[callID]
		delete(s.approvals, callID)
		delete(s.approvalDigests, callID)
		delete(s.approvalExpirations, callID)
		s.mu.Unlock()
		return !present
	}
	emitReq()
	select {
	case ok := <-ch:
		deregister()
		if ctx.Err() != nil {
			return gateCanceled
		}
		if ok {
			return gateApproved
		}
		return gateDenied
	case <-ctx.Done():
		deregister()
		return gateCanceled
	case <-time.After(timeout):
		if deregister() {
			// Approve beat the timer — its decision is buffered; read it.
			select {
			case ok := <-ch:
				if ctx.Err() != nil {
					return gateCanceled
				}
				if ok {
					return gateApproved
				}
				return gateDenied
			default:
			}
		}
		if ctx.Err() != nil {
			return gateCanceled
		}
		return gateTimedOut
	}
}
