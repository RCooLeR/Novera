package agent

import (
	"context"
	"fmt"
	"strings"
)

// --- tools ---

type tool struct {
	description string
	parameters  map[string]any
	mutating    bool // modifies the workspace; gated behind approval
	gated       bool // non-mutating but sensitive (e.g. reads DB rows); gated behind approval
	run         func(args map[string]any) (string, error)
	runContext  func(context.Context, map[string]any) (string, error)
	runDatabase func(context.Context, map[string]any, databaseApproval) (string, error)
	runFile     func(args map[string]any, approved approvalIntentState) (string, error)
}

// buildTools is called once in New; closures capture s. Returns the tool map
// plus a stable name order so the wire payload is deterministic (cache-friendly).
func (s *Service) buildTools() (map[string]tool, []string) {
	m := map[string]tool{
		"update_plan": {
			description: `Record or update your ordered task plan and keep it CURRENT. 'steps' is an array of objects, each {"title": short step text, "status": "todo" | "in_progress" | "done"}. Call this first with every step "todo", then call it again as you work to flip the step you're on to "in_progress" and finished steps to "done". Keep exactly one step "in_progress" at a time.`,
			parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"steps": map[string]any{
						"type":        "array",
						"description": "Ordered plan steps, each with its status",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"title":  map[string]any{"type": "string", "description": "Short step description"},
								"status": map[string]any{"type": "string", "enum": []string{"todo", "in_progress", "done"}, "description": "Step status"},
							},
							"required": []string{"title", "status"},
						},
					},
				},
				"required": []string{"steps"},
			},
			run: func(map[string]any) (string, error) { return "Plan updated.", nil },
		},
	}
	s.registerInspectTools(m)
	s.registerDataTools(m)
	s.registerDatabaseTools(m)
	s.registerChangesTools(m)
	s.registerActionsTools(m)
	return m, append([]string(nil), allAgentToolNames...)
}

func strSchema(props map[string]any, required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}
func prop(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func (s *Service) systemPromptForTools(names []string) string {
	var b strings.Builder
	b.WriteString(systemPrompt)
	b.WriteString("\n\nActive tools for this run:\n")
	for _, name := range names {
		t, ok := s.toolset[name]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "- %s: %s\n", name, t.description)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *Service) toolDefsFor(names []string) []wireToolDef {
	defs := make([]wireToolDef, 0, len(names))
	for _, name := range names {
		t := s.toolset[name]
		defs = append(defs, wireToolDef{
			Type:     "function",
			Function: wireToolFunc{Name: name, Description: t.description, Parameters: t.parameters},
		})
	}
	return defs
}
