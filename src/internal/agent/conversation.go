package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ResetConversation cancels and awaits the active run before clearing the
// backend transcript. Workspace transitions must propagate a returned timeout:
// proceeding while a context-free legacy tool is still running would let work
// from the old workspace cross into the new one.
func (s *Service) ResetConversation() error {
	return s.resetConversation("")
}

// BeginWorkspaceTransition closes Agent admission before canceling and waiting
// for old-workspace work. The returned opaque token must be passed to
// EndWorkspaceTransition only after Workspace.Open/Close (including any
// rollback) has settled. A newer Begin supersedes older tokens, so a stale
// renderer continuation cannot reopen admission during a newer transition.
func (s *Service) BeginWorkspaceTransition() (string, error) {
	s.mu.Lock()
	if s.transitionToken == "" || !s.transitionSnapshotSet {
		snapshot := s.session
		// The live transcript may already contain this active turn's user message
		// and an unpaired assistant tool call. Reset cancellation rolls that work
		// back, so a failed transition must restore the same immutable pre-run
		// snapshot rather than resurrecting the partial turn.
		for _, lease := range s.runs {
			if !lease.finishing && lease.sessionID == s.sessionID {
				snapshot = lease.sessionBefore
				break
			}
		}
		s.transitionSession = cloneWireMessages(snapshot)
		s.transitionSnapshotSet = true
	}
	s.transitionSeq++
	token := fmt.Sprintf("workspace-transition-%d", s.transitionSeq)
	s.transitionToken = token
	s.mu.Unlock()

	if err := s.resetConversation(token); err != nil {
		// Reset timed out before the caller was allowed to mutate the workspace.
		// Reopen admission for the unchanged root, but only if this Begin is still
		// the latest transition owner. The retained run lease independently keeps
		// overlapping work from being admitted until it really exits.
		s.AbortWorkspaceTransition(token)
		return "", err
	}
	// A newer Begin may have superseded this token while both callers were
	// waiting for the same active run to drain. Never hand a caller an already
	// stale token: it could otherwise mutate the workspace before its eventual
	// End is (correctly) ignored as obsolete.
	s.mu.Lock()
	current := token == s.transitionToken
	s.mu.Unlock()
	if !current {
		return "", errors.New("workspace transition was superseded while waiting for Agent shutdown")
	}
	return token, nil
}

// EndWorkspaceTransition reopens Agent admission for the current transition.
// Stale or duplicate tokens are intentionally ignored.
func (s *Service) EndWorkspaceTransition(token string) {
	s.mu.Lock()
	if token != "" && token == s.transitionToken {
		s.taskID = ""
		s.pausedTasks = nil
		if s.rollback != nil {
			s.rollback.reset()
		}
		s.transitionToken = ""
		s.transitionSession = nil
		s.transitionSnapshotSet = false
	}
	s.mu.Unlock()
}

// AbortWorkspaceTransition reattaches the pre-transition transcript when the
// old workspace remained (or was restored). Like End, the opaque token makes a
// stale renderer continuation harmless.
func (s *Service) AbortWorkspaceTransition(token string) {
	s.mu.Lock()
	if token != "" && token == s.transitionToken {
		s.session = cloneWireMessages(s.transitionSession)
		s.transitionToken = ""
		s.transitionSession = nil
		s.transitionSnapshotSet = false
	}
	s.mu.Unlock()
}

func (s *Service) resetConversation(requiredTransitionToken string) error {
	type pendingStop struct {
		runID  string
		cancel context.CancelFunc
		done   <-chan struct{}
	}
	s.mu.Lock()
	if requiredTransitionToken != "" && requiredTransitionToken != s.transitionToken {
		s.mu.Unlock()
		return errors.New("workspace transition was superseded before Agent reset")
	}
	before := s.session
	stops := make([]pendingStop, 0, len(s.runs))
	for runID, lease := range s.runs {
		var cancel context.CancelFunc
		if !lease.finishing {
			if lease.sessionID == s.sessionID {
				before = lease.sessionBefore
			}
			lease.cancelRequested = true
			cancel = lease.cancel
		}
		stops = append(stops, pendingStop{runID: runID, cancel: cancel, done: lease.done})
	}
	s.session = nil
	if requiredTransitionToken == "" && s.transitionToken != "" {
		// An explicit Clear Chat racing a workspace transition supersedes the
		// saved transcript too; a later Abort must not resurrect cleared history.
		s.transitionSession = nil
		s.transitionSnapshotSet = true
	}
	s.sessionID++
	resetID := s.sessionID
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
	// Context cancellation is synchronous. Clear registration only after every
	// waiter can observe ctx.Done, so an absent entry can never be mistaken for
	// an approval delivery while Reset is still about to cancel it.
	s.mu.Lock()
	for _, stop := range stops {
		prefix := stop.runID + "-"
		for callID := range s.approvals {
			if strings.HasPrefix(callID, prefix) {
				delete(s.approvals, callID)
				delete(s.approvalDigests, callID)
				delete(s.approvalExpirations, callID)
			}
		}
	}
	s.mu.Unlock()
	if len(stops) == 0 {
		return nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, stop := range stops {
		select {
		case <-stop.done:
		case <-timer.C:
			s.mu.Lock()
			if s.sessionID == resetID && requiredTransitionToken == "" && s.transitionToken == "" {
				s.session = before
			}
			s.mu.Unlock()
			return fmt.Errorf("agent run did not stop within %s; workspace transition blocked", timeout)
		}
	}
	return nil
}

func (s *Service) appendSession(runID string, sessionID int, msgs ...wireMsg) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	lease := s.runs[runID]
	if sessionID != s.sessionID || lease == nil || lease.cancelRequested {
		return false
	}
	for _, msg := range msgs {
		s.session = append(s.session, cloneWireMsg(msg))
	}
	s.session = trimConversationMessages(s.session)
	return true
}

func trimConversationMessages(msgs []wireMsg) []wireMsg {
	return trimWireMessages(msgs, maxConversationMessages, maxAgentTranscriptBytes)
}

func cloneWireMessages(msgs []wireMsg) []wireMsg {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]wireMsg, 0, len(msgs))
	for _, msg := range msgs {
		out = append(out, cloneWireMsg(msg))
	}
	return out
}

func cloneWireMsg(msg wireMsg) wireMsg {
	if len(msg.ToolCalls) == 0 {
		return msg
	}
	msg.ToolCalls = cloneWireToolCalls(msg.ToolCalls)
	return msg
}

func cloneWireToolCalls(calls []wireToolCall) []wireToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]wireToolCall, len(calls))
	copy(out, calls)
	return out
}

func toolSelectionText(msgs []wireMsg) string {
	return boundedSelectionText(msgs)
}

func scopeToolCallIDs(runID string, calls []wireToolCall, next *int) {
	for idx := range calls {
		(*next)++
		calls[idx].ID = fmt.Sprintf("%s-tool-%d", runID, *next)
	}
}

// windowMessages returns a recency-trimmed copy of the transcript to send to
// the provider: leading system message(s) are kept, then only the latest
// assistant+tool "rounds" plus the user message that led into the first kept
// round. The cut never starts on a tool message, so tool results are not
// orphaned from their assistant tool_calls (which OpenAI-compatible APIs
// reject). The caller keeps a separately byte/count-bounded local slice; this
// applies the provider's tighter user-configured recency window.
func windowMessages(msgs []wireMsg, keepGroups int) []wireMsg {
	if keepGroups <= 0 || len(msgs) <= 2 {
		return msgs
	}
	// Preserve leading system message(s).
	head := 0
	for head < len(msgs) && msgs[head].Role == "system" {
		head++
	}
	rest := msgs[head:]
	// A group starts at each assistant message; tool/user-nudge messages belong
	// to the group that precedes them.
	var starts []int
	for i, m := range rest {
		if m.Role == "assistant" {
			starts = append(starts, i)
		}
	}
	if len(starts) <= keepGroups {
		return msgs // nothing old enough to trim
	}
	cut := starts[len(starts)-keepGroups] // index in rest of the first kept assistant
	for i := cut - 1; i >= 0; i-- {
		if rest[i].Role == "user" {
			cut = i
			break
		}
		if rest[i].Role == "assistant" {
			break
		}
	}
	out := make([]wireMsg, 0, head+1+len(rest)-cut)
	out = append(out, msgs[:head]...)
	out = append(out, wireMsg{Role: "system", Content: "(Earlier steps omitted to stay within the context limit; continue from the recent results below.)"})
	out = append(out, rest[cut:]...)
	return out
}

// Pin the initiating request even when bounded local history or the provider
// window has dropped it. Reserve space for the prompt before trimming groups.
func providerMessages(messages []wireMsg, groups int, prompt string) []wireMsg {
	window := trimRunMessages(windowMessages(messages, groups))
	head := 0
	var used int64
	for _, msg := range window {
		if msg.Role == "user" && msg.Content == prompt {
			return window
		}
	}
	for head < len(window) && window[head].Role == "system" {
		used += wireMessagePayloadBytes(window[head])
		head++
	}
	user := wireMsg{Role: "user", Content: prompt}
	budget := maxAgentTranscriptBytes - used - wireMessagePayloadBytes(user)
	rest := trimWireMessages(window[head:], maxConversationMessages-head-1, budget)
	out := make([]wireMsg, 0, head+1+len(rest))
	out = append(out, window[:head]...)
	out = append(out, user)
	return append(out, rest...)
}

func skippedToolReplies(calls []wireToolCall) []wireMsg {
	var replies []wireMsg
	for _, call := range calls {
		replies = append(replies, wireMsg{
			Role: "tool", ToolCallID: call.ID, Name: call.Function.Name,
			Content: "Skipped because an earlier action was not approved.",
		})
	}
	return replies
}
