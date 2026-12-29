package agent

import (
	"strings"
)

// parsePlan reads update_plan args tolerantly: each step may be a plain string
// (status defaults to "todo") or an object {title,status}. Status is normalised
// to todo|in_progress|done so a model's loose wording still renders correctly.
func parsePlan(args map[string]any) []planStep {
	raw, ok := args["steps"].([]any)
	if !ok {
		return nil
	}
	out := make([]planStep, 0, len(raw))
	for _, item := range raw {
		switch v := item.(type) {
		case string:
			if title := strings.TrimSpace(v); title != "" {
				out = append(out, planStep{Title: title, Status: "todo"})
			}
		case map[string]any:
			title := strings.TrimSpace(firstStr(v, "title", "step", "text", "name", "description"))
			if title == "" {
				continue
			}
			out = append(out, planStep{Title: title, Status: normalizePlanStatus(getStr(v, "status"))})
		}
	}
	return out
}

func hasOpenPlanStep(steps []planStep) bool {
	for _, step := range steps {
		if step.Status != "done" {
			return true
		}
	}
	return false
}

func shouldFinishAfterToolTurnContent(content string, calls []wireToolCall, plan []planStep) bool {
	text := strings.TrimSpace(content)
	if text == "" || len(plan) == 0 || !toolCallsOnlyUpdatePlan(calls) {
		return false
	}
	return len([]rune(text)) >= 240 || !hasOpenPlanStep(plan)
}

// Only an accepted plan from this turn can retire the tools. A rejected
// update must leave both the earlier plan and the ability to retry intact.
func completedPlanTurn(calls []wireToolCall, updated []planStep) bool {
	return len(updated) != 0 && toolCallsOnlyUpdatePlan(calls) && !hasOpenPlanStep(updated)
}

func toolCallsOnlyUpdatePlan(calls []wireToolCall) bool {
	if len(calls) == 0 {
		return false
	}
	for _, call := range calls {
		if normalizeToolName(call.Function.Name) != "update_plan" {
			return false
		}
	}
	return true
}

func visibleAssistantContent(content string) string {
	// Provider protocol data is already represented structurally in tool_calls.
	// Free-form content is therefore user-visible by contract: guessing that a
	// phrase such as "analysis" or a denial report is private can truncate valid
	// prose/code and makes copying differ from the provider response.
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n"))
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func normalizePlanStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "in_progress", "in-progress", "inprogress", "doing", "active", "current", "started", "wip", "running":
		return "in_progress"
	case "done", "complete", "completed", "finished", "closed", "resolved":
		return "done"
	default:
		return "todo"
	}
}
