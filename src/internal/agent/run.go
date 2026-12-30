package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"novera/internal/jobs"
	"novera/internal/settings"
)

func (s *Service) run(ctx context.Context, runID, jobID, prompt string, sessionID int, session []wireMsg, appSettings settings.Settings, key string) {
	// Registered first so it executes last: the active-run lease is not released
	// until panic reporting, job finalization, session writes, and terminal events
	// have all completed. Cancel only signals ctx; it never releases this lease.
	defer func() {
		s.mu.Lock()
		for callID := range s.approvals {
			if strings.HasPrefix(callID, runID+"-") {
				delete(s.approvals, callID)
				delete(s.approvalDigests, callID)
				delete(s.approvalExpirations, callID)
			}
		}
		if lease := s.runs[runID]; lease != nil {
			close(lease.done)
		}
		delete(s.runs, runID)
		s.mu.Unlock()
	}()
	// Job outcome: defaults to failed so an unexpected return path still closes
	// the ledger entry; terminal points below set success, and the finalizer
	// promotes to canceled when the context was cancelled. It runs after panic
	// recovery but before the active-run lease is released.
	jobStatus := jobs.StatusFailed
	jobErr := ""
	finishSuccessfully := func() {
		// The terminal event is the success linearization point. If Cancel marked
		// the lease first, emitActive suppresses done; report cancellation and keep
		// the job ledger consistent with the transcript rollback.
		if s.emitActive(runID, agentEvent{RunID: runID, Type: "done"}) {
			jobStatus = jobs.StatusSuccess
			return
		}
		jobStatus = jobs.StatusCanceled
		jobErr = "run canceled before successful completion"
		s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
	}
	defer func() {
		canceled := ctx.Err() != nil
		s.mu.Lock()
		if lease := s.runs[runID]; lease != nil && lease.cancelRequested {
			canceled = true
		}
		s.mu.Unlock()
		if canceled && jobStatus != jobs.StatusSuccess {
			jobStatus = jobs.StatusCanceled
		}
		if jobErr != "" {
			// Provider errors can quote requests or file content.
			jobErr = "See the current task for details."
		}
		jobs.Finish(s.jobs, jobID, jobStatus, jobErr)
	}()
	// Once run begins unwinding, Cancel must not roll back an already completed
	// transcript or change a successful job into canceled during finalization.
	defer func() {
		s.mu.Lock()
		if lease := s.runs[runID]; lease != nil {
			lease.finishing = true
		}
		s.mu.Unlock()
	}()
	// A panic in a provider call / JSON decode must not take down the whole app —
	// surface it as a run error instead.
	defer func() {
		if r := recover(); r != nil {
			// A panic can occur after an assistant tool-call message was appended
			// but before its paired tool result. Restore the immutable pre-run
			// snapshot so the next provider request never inherits an invalid wire
			// transcript.
			s.mu.Lock()
			if lease := s.runs[runID]; lease != nil && lease.sessionID == s.sessionID {
				s.session = cloneWireMessages(lease.sessionBefore)
			}
			s.mu.Unlock()
			jobErr = fmt.Sprintf("crashed: %v", r)
			s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: fmt.Sprintf("Agent run crashed: %v", r), RolledBack: true})
		}
	}()

	cfg := appSettings.LLM
	agentCfg := appSettings.Agent.Normalized()

	activeToolNames := selectToolNamesForPrompt(prompt + "\n" + toolSelectionText(session))
	systemMessage := wireMsg{Role: "system", Content: s.systemPromptForTools(activeToolNames)}
	if err := validateWireMessage(systemMessage); err != nil {
		jobErr = "Agent system prompt exceeds its internal message budget: " + err.Error()
		s.emitErrorOrCancellation(runID, jobErr)
		return
	}
	messages := trimRunMessages(append([]wireMsg{systemMessage}, cloneWireMessages(session)...))
	toolDefs := s.toolDefsFor(activeToolNames)
	activeToolSet := toolNameSet(activeToolNames)
	seen := newBoundedToolCallHistory(maxAgentSeenSignatures)
	var currentPlan []planStep
	retriedNoProgressCompletion := false
	forceFinalAnswer := false
	nextToolCallID := 0
	jobs.Append(s.jobs, jobID, fmt.Sprintf("active tools: %s", strings.Join(activeToolNames, ", ")))
	jobs.Append(s.jobs, jobID, fmt.Sprintf("limits: requestTimeout=%s stepBatch=%d maxSteps=%d historyWindow=%d maxToolOutput=%d commandTimeout=%s",
		cfg.RequestTimeout(), agentCfg.StepBatch, agentCfg.MaxTotalSteps, agentCfg.HistoryWindowGroups, agentCfg.MaxToolOutputChars, agentCfg.CommandTimeout()))

	totalSteps := 0
	for {
		batchEnd := min(totalSteps+agentCfg.StepBatch, agentCfg.MaxTotalSteps)
		for totalSteps < batchEnd {
			if s.runCanceled(runID, ctx) {
				s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
				return
			}
			// Retries for malformed or empty responses also consume a step.
			totalSteps++
			// Bound each completion so a wedged provider can't hang a step. The
			// completion is non-streaming, so this must cover the model's whole
			// generation time (plus first-call model load) — hence the generous,
			// user-configurable budget rather than a fixed wall clock. The closure
			// scopes ccancel to this iteration — released even if complete panics,
			// with no per-iteration timer accumulation.
			comp, err := func() (completion, error) {
				cctx, ccancel := context.WithTimeout(ctx, cfg.RequestTimeout())
				defer ccancel()
				// Send a recency-windowed view. The local transcript is independently
				// byte/count bounded while preserving recent tool-call/result pairing.
				wireTools := toolDefs
				if forceFinalAnswer {
					wireTools = nil
				}
				return s.complete(cctx, runID, cfg.BaseURL, cfg.Model, key, providerMessages(messages, agentCfg.HistoryWindowGroups, prompt), wireTools)
			}()
			// A custom/misbehaving RoundTripper can return a response after its
			// request context was canceled. Treat cancellation as authoritative and
			// discard that late response before it can emit or enter session state.
			if s.runCanceled(runID, ctx) {
				s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
				return
			}
			if err != nil {
				// The per-completion deadline (not a user cancel — ctx is still
				// live) is the common failure with a slow local model. Translate
				// the opaque "context deadline exceeded" into an actionable hint.
				text := err.Error()
				if errors.Is(err, context.DeadlineExceeded) {
					text = fmt.Sprintf("The model didn't respond within %s. If your model is slow (a large model, or the first call after load), raise \"Request timeout\" in the Assistant provider settings.", cfg.RequestTimeout())
				}
				s.emitErrorOrCancellation(runID, text)
				jobErr = text
				return
			}
			visibleContent := visibleAssistantContent(comp.Content)
			if len(comp.ToolCalls) == 0 {
				if visibleContent != "" {
					if !s.appendSession(runID, sessionID, wireMsg{Role: "assistant", Content: visibleContent}) {
						s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
						return
					}
					s.emitActive(runID, agentEvent{RunID: runID, Type: "assistant_text", Text: visibleContent})
					jobs.Append(s.jobs, jobID, "Assistant response received")
					finishSuccessfully()
					return
				}
				if forceFinalAnswer {
					text := "The model stopped during the forced final-answer turn without providing visible text."
					s.emitErrorOrCancellation(runID, text)
					jobErr = text
					return
				}
				if hasOpenPlanStep(currentPlan) {
					if !retriedNoProgressCompletion {
						retriedNoProgressCompletion = true
						messages = appendRunMessages(messages,
							wireMsg{Role: "assistant", Content: comp.Content},
							wireMsg{
								Role:    "user",
								Content: "You stopped without a visible answer and without completing the visible plan. Continue now by emitting real tool_calls if more data is needed. If you already have enough information, provide the final answer in normal assistant text. Only write files when the user explicitly asked for a saved/exported output path.",
							},
						)
						continue
					}
					text := "The model stopped without completing the plan, emitting a tool call, or providing a visible answer. This provider may not support OpenAI-compatible tool calls reliably."
					s.emitErrorOrCancellation(runID, text)
					jobErr = text
					return
				}
				finishSuccessfully()
				return
			}
			if !prepareToolCalls(comp.ToolCalls) {
				if retriedNoProgressCompletion {
					jobErr = "The model repeatedly returned a missing tool name or invalid JSON arguments. No action in that batch ran."
					s.emitErrorOrCancellation(runID, jobErr)
					return
				}
				retriedNoProgressCompletion = true
				messages = appendRunMessages(messages, wireMsg{
					Role:    "user",
					Content: "No action in the last batch ran. Retry with a nonempty tool name and a JSON object of arguments for each call.",
				})
				continue
			}
			knownCalls := 0
			var updatedPlan []planStep
			// Provider call IDs are untrusted and may be missing or reused across
			// runs. Replace every one with a run-scoped monotonic ID before it is
			// echoed into the transcript or used as an approval key. A delayed
			// approval from an old run therefore cannot authorize a later action.
			scopeToolCallIDs(runID, comp.ToolCalls, &nextToolCallID)
			// Some local OpenAI-compatible providers return normal assistant text
			// and tool_calls in the same message. Keep the tool-call message clean
			// for protocol pairing, then surface the visible text after the tools
			// have been answered so combined "plan + final result" turns don't
			// disappear from chat.
			assistantMsg := wireMsg{Role: "assistant", ToolCalls: comp.ToolCalls}
			messages = appendRunMessages(messages, assistantMsg)
			if !s.appendSession(runID, sessionID, assistantMsg) {
				s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
				return
			}
			for index, tc := range comp.ToolCalls {
				canon, known := s.toolCanonical[normalizeToolName(tc.Function.Name)]
				if known {
					// A known tool is always executed now (dispatch activates it on
					// demand), so it counts as real progress — only truly invented
					// pseudo-tools leave knownCalls at 0.
					knownCalls++
				}
				sigName := normalizeToolName(tc.Function.Name)
				if known {
					sigName = canon
				}
				var result dispatchResult
				if seen.observe(sigName, tc.Function.Arguments) > 1 {
					result.output = "This call already ran since the last change. Use its previous result or try a different step."
					if !s.emitActive(runID, toolOutcome(runID, tc.ID, tc.Function.Name, result.output, "skipped")) {
						s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
						return
					}
				} else {
					result = s.dispatch(ctx, runID, tc, activeToolSet, activeToolNames, agentCfg)
				}
				if result.canceled || s.runCanceled(runID, ctx) {
					s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
					return
				}
				toolMsg := wireMsg{Role: "tool", ToolCallID: tc.ID, Name: tc.Function.Name, Content: result.output}
				messages = appendRunMessages(messages, toolMsg)
				if !s.appendSession(runID, sessionID, toolMsg) {
					s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
					return
				}
				if result.changed {
					seen = newBoundedToolCallHistory(maxAgentSeenSignatures)
				}
				if result.denied {
					// The provider requires one reply per call, including calls
					// after the denied action. Never dispatch the remaining batch.
					if !s.appendSession(runID, sessionID, skippedToolReplies(comp.ToolCalls[index+1:])...) {
						s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
						return
					}
					text := fmt.Sprintf("Action not approved: %s was not run. %s", result.tool, result.output)
					jobs.Append(s.jobs, jobID, "Action not approved")
					jobErr = text
					jobStatus = jobs.StatusCanceled
					s.emitErrorOrCancellation(runID, text)
					return
				}
				if result.stale {
					// A new attempt will capture a fresh intent and require a new decision.
					seen.allowRetry(sigName, tc.Function.Arguments)
				}
				if len(result.plan) > 0 {
					updatedPlan = result.plan
					currentPlan = result.plan
				}
				if known {
					jobs.Append(s.jobs, jobID, fmt.Sprintf("%s returned %d bytes", canon, len(result.output)))
				}
			}
			// Grow the active tool set as the task evolves: union in any tool the
			// model reached for (activated on demand above) plus any group the
			// accumulated conversation now implies, then rebuild the wire defs and
			// the system summary. The set only ever grows, so a focused start can
			// pick up a capability a later step needs instead of dead-ending.
			if growActiveTools(messages, activeToolSet) {
				activeToolNames = orderedToolSubset(activeToolSet)
				toolDefs = s.toolDefsFor(activeToolNames)
				updatedSystem := wireMsg{Role: "system", Content: s.systemPromptForTools(activeToolNames)}
				if err := validateWireMessage(updatedSystem); err != nil {
					jobErr = "Agent system prompt exceeds its internal message budget: " + err.Error()
					s.emitErrorOrCancellation(runID, jobErr)
					return
				}
				messages[0] = updatedSystem
				messages = trimRunMessages(messages)
			}
			if visibleContent != "" {
				textMsg := wireMsg{Role: "assistant", Content: visibleContent}
				messages = appendRunMessages(messages, textMsg)
				if !s.appendSession(runID, sessionID, textMsg) {
					s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
					return
				}
				s.emitActive(runID, agentEvent{RunID: runID, Type: "assistant_text", Text: visibleContent})
				jobs.Append(s.jobs, jobID, "Assistant response received")
				if shouldFinishAfterToolTurnContent(visibleContent, comp.ToolCalls, updatedPlan) {
					finishSuccessfully()
					return
				}
			}
			if knownCalls == 0 {
				if !retriedNoProgressCompletion {
					retriedNoProgressCompletion = true
					messages = appendRunMessages(messages, wireMsg{
						Role:    "user",
						Content: fmt.Sprintf("The tool calls you just emitted were not valid active Novera tools. Do not use pseudo-tools such as thought, analysis, or channel. Continue by calling one of these active function tools exactly as named, with valid JSON arguments: %s.", strings.Join(activeToolNames, ", ")),
					})
					continue
				}
				text := "The model repeatedly emitted invalid pseudo-tool calls instead of Novera tools. This provider may not support OpenAI-compatible tool calls reliably."
				s.emitErrorOrCancellation(runID, text)
				jobErr = text
				return
			}
			retriedNoProgressCompletion = false
			forceFinalAnswer = completedPlanTurn(comp.ToolCalls, updatedPlan)
			if forceFinalAnswer {
				messages = appendRunMessages(messages, wireMsg{
					Role:    "user",
					Content: "The visible plan is complete. Do not call tools. Provide the final answer now in normal assistant text.",
				})
			}
		}
		// Reached a checkpoint without finishing. Absolute backstop first…
		if totalSteps >= agentCfg.MaxTotalSteps {
			jobErr = fmt.Sprintf("reached the absolute step ceiling (%d)", agentCfg.MaxTotalSteps)
			s.emitErrorOrCancellation(runID, fmt.Sprintf("Reached the absolute step ceiling (%d). Send another message to continue.", agentCfg.MaxTotalSteps))
			return
		}
		// …then ask the user whether to keep going.
		continueDecision := s.awaitContinue(ctx, runID, totalSteps)
		if continueDecision == gateCanceled {
			jobStatus = jobs.StatusCanceled
			jobErr = "run canceled at continuation checkpoint"
			s.emitTerminal(runID, agentEvent{RunID: runID, Type: "error", Text: "Run cancelled."})
			return
		}
		if continueDecision != gateApproved {
			finishSuccessfully()
			return
		}
		messages = appendRunMessages(messages, wireMsg{
			Role:    "user",
			Content: fmt.Sprintf("Continue. You have used %d steps so far; keep working toward the goal and stop calling tools once it's complete.", totalSteps),
		})
	}
}
