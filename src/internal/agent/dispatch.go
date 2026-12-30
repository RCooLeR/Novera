package agent

import (
	"context"
	"fmt"
	"strings"

	"novera/internal/settings"
)

type dispatchResult struct {
	output   string
	changed  bool
	stale    bool
	plan     []planStep
	denied   bool
	canceled bool
	tool     string
}

func (s *Service) dispatch(ctx context.Context, runID string, tc wireToolCall, active map[string]bool, activeNames []string, cfg settings.Agent) dispatchResult {
	if s.runCanceled(runID, ctx) {
		return dispatchResult{canceled: true, tool: tc.Function.Name}
	}
	name := tc.Function.Name
	args := parseArgs(tc.Function.Arguments)

	canon, known := s.toolCanonical[normalizeToolName(name)]
	if !known {
		out := fmt.Sprintf("Unknown tool %q. Active tools: %s. Call one of these exactly.", name, strings.Join(activeNames, ", "))
		s.emitActive(runID, toolOutcome(runID, tc.ID, name, out, "error"))
		return dispatchResult{output: out, tool: name}
	}
	name = canon
	if !active[name] {
		// Activate-on-demand: the model reached for a real tool the initial
		// keyword gate didn't pre-enable. Enable it for the rest of the run and
		// run it now instead of dead-ending — the mutating/gated approval gate
		// below remains the real safety boundary. run() rebuilds the wire tool
		// list from `active` after this batch so the model formally sees it too.
		active[name] = true
	}
	if !s.emitActive(runID, agentEvent{RunID: runID, Type: "tool_call", CallID: tc.ID, Tool: name, Args: tc.Function.Arguments}) {
		return dispatchResult{canceled: true, tool: name}
	}
	t := s.toolset[name]
	if err := validateToolInputs(name, t.parameters, args); err != nil {
		out := "Invalid tool arguments: " + err.Error()
		s.emitActive(runID, toolOutcome(runID, tc.ID, name, out, "error"))
		return dispatchResult{output: out, tool: name}
	}
	var steps []planStep
	if name == "update_plan" {
		steps = parsePlan(args)
		if len(steps) == 0 {
			out := "Provide at least one named step in steps."
			s.emitActive(runID, toolOutcome(runID, tc.ID, name, out, "error"))
			return dispatchResult{output: out, tool: name}
		}
		s.emitActive(runID, agentEvent{RunID: runID, Type: "plan", Plan: steps})
	}
	decision := "auto"
	intentDigest := ""
	var approved approvalIntentState
	if t.mutating || t.gated {
		gate, intent, approvalErr := s.awaitApproval(ctx, runID, tc.ID, name, tc.Function.Arguments)
		intentDigest = intent.digest
		if approvalErr != nil {
			out := "The action was not run because its exact approval intent could not be created: " + approvalErr.Error()
			s.recordRunAction(auditAction{RunID: runID, CallID: tc.ID, Tool: name, Args: args, Decision: "invalid_intent", Status: "error", ResultBytes: len(out), IntentDigest: intentDigest})
			s.emitActive(runID, toolOutcome(runID, tc.ID, name, out, "error"))
			return dispatchResult{output: out, tool: name}
		}
		if gate != gateApproved {
			out := deniedToolOutput(gate)
			status := string(gate)
			s.recordRunAction(auditAction{RunID: runID, CallID: tc.ID, Tool: name, Args: args, Decision: string(gate), Status: status, ResultBytes: len(out), IntentDigest: intentDigest})
			if gate == gateCanceled {
				return dispatchResult{canceled: true, tool: name}
			}
			s.emitActive(runID, toolOutcome(runID, tc.ID, name, out, string(gate)))
			return dispatchResult{output: out, denied: gate != gateStale, stale: gate == gateStale, tool: name}
		}
		decision = "approved"
		approved = intent
	}
	// Cancellation is authoritative over an approval that became ready at the
	// same time. If Cancel won before this dispatch point, never start the tool.
	if s.runCanceled(runID, ctx) {
		s.recordRunAction(auditAction{RunID: runID, CallID: tc.ID, Tool: name, Args: args, Decision: "canceled", Status: "canceled", IntentDigest: intentDigest})
		return dispatchResult{canceled: true, tool: name}
	}
	// Tools that can block outside the process must honour the run's context
	// (cancel / run-timeout), so dispatch them with ctx rather than their
	// ctx-less closures.
	var out string
	var err error
	switch {
	case name == "run_command":
		// A later folder switch must never redirect the approved command.
		out, err = s.runCommandAt(ctx, approved.workspaceRoot, approved.workspaceGeneration, getStr(args, "command"), cfg.CommandTimeout())
	case name == "http_request":
		out, err = s.runHTTPRequest(ctx, args)
	case t.runDatabase != nil:
		if approved.database == nil {
			err = fmt.Errorf("missing database approval for %s", name)
		} else {
			out, err = t.runDatabase(ctx, args, *approved.database)
		}
	case t.runContext != nil:
		out, err = t.runContext(ctx, args)
	default:
		lease, ok := s.beginContextlessDispatch(runID, ctx)
		if !ok {
			return dispatchResult{canceled: true, tool: name}
		}
		func() {
			defer lease.contextlessMu.Unlock()
			if t.runFile != nil {
				out, err = t.runFile(args, approved)
				return
			}
			out, err = t.run(args)
		}()
	}
	// Stop can still roll back the transcript, but it cannot undo a
	// completed file change. Send its receipt before the terminal event.
	committed := err == nil && decision == "approved" && (t.runFile != nil || name == "rollback_file_mutation")
	if committed {
		s.emitFileReceipt(toolResultEvent(runID, tc.ID, name, clip(out, cfg.Normalized().MaxToolOutputChars)))
	}
	if s.runCanceled(runID, ctx) {
		status := "completed_after_cancel"
		if err != nil {
			status = "error_after_cancel"
		}
		s.recordRunAction(auditAction{RunID: runID, CallID: tc.ID, Tool: name, Args: args, Decision: decision, Status: status, ResultBytes: len(out), IntentDigest: intentDigest})
		return dispatchResult{canceled: true, tool: name}
	}
	if err != nil {
		if strings.TrimSpace(out) == "" {
			out = "error: " + err.Error() + recoveryHint(err)
		} else {
			out = "error: " + err.Error() + recoveryHint(err) + "\n" + strings.TrimRight(out, "\r\n")
		}
	}
	out = clip(out, cfg.Normalized().MaxToolOutputChars)
	status := "ok"
	if err != nil {
		status = "error"
	}
	s.recordRunAction(auditAction{RunID: runID, CallID: tc.ID, Tool: name, Args: args, Decision: decision, Status: status, ResultBytes: len(out), IntentDigest: intentDigest})
	event := toolResultEvent(runID, tc.ID, name, out)
	if err != nil {
		event.Outcome = "error"
	}
	if !committed {
		s.emitActive(runID, event)
	}
	return dispatchResult{output: out, tool: name, plan: steps, changed: t.mutating && (err == nil || name == "run_command")}
}
