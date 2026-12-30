package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"novera/internal/settings"
)

func TestRejectedPlansAndInvalidApprovalIntentsAllowCorrection(t *testing.T) {
	ws := trustedTestWorkspace(t)
	service := &Service{
		ws:            ws,
		runs:          map[string]*runLease{"r": {workspace: testAgentWorkspace(t, ws), done: make(chan struct{})}},
		toolCanonical: make(map[string]string),
	}
	service.toolset, _ = service.buildTools()
	for _, test := range []struct{ tool, args string }{
		{"run_command", `{"command":"echo ok","dryRun":true}`},
		{"db_query", `{"connectionId":"local","sql":"SELECT 1","limit":5}`},
		{"update_plan", `{"steps":[{"title":"Review","status":"todo","extra":1}]}`},
		{"http_request", `{"url":"https://example.com","headers":{"X-Test":12}}`},
		{"update_plan", `{"steps":"invalid"}`},
		{"update_plan", `{"steps":[{"title":" "}] }`},
		{"write_file", `{"path":".git/config","content":"test"}`},
	} {
		service.toolCanonical[normalizeToolName(test.tool)] = test.tool
		call := wireToolCall{ID: "r1", Function: wireFunc{Name: test.tool, Arguments: test.args}}
		result := service.dispatch(context.Background(), "r", call, map[string]bool{}, nil, settings.Agent{})
		if result.canceled || result.denied || result.changed || result.output == "" || len(result.plan) != 0 {
			t.Fatalf("unexpected result for %s: %+v", test.tool, result)
		}
		if completedPlanTurn([]wireToolCall{call}, result.plan) {
			t.Fatal("a rejected plan disabled subsequent tools")
		}
	}
}

func TestPrepareToolCallsProtectsProviderHistory(t *testing.T) {
	calls := []wireToolCall{{Function: wireFunc{Name: "list_files", Arguments: " "}}}
	if !prepareToolCalls(calls) || calls[0].Function.Arguments != "{}" || calls[0].Type != "function" {
		t.Fatal("parameterless tool must send the empty JSON object")
	}
	for _, fn := range []wireFunc{
		{Name: "  ", Arguments: "{}"},
		{Name: "read_file", Arguments: "null"},
		{Name: "read_file", Arguments: "["},
		{Name: "read_file", Arguments: `{"path":"one","path":"two"}`},
	} {
		if prepareToolCalls(append(calls, wireToolCall{Function: fn})) {
			t.Errorf("accepted malformed call %+v", fn)
		}
	}
	tools, _ := (&Service{}).buildTools()
	args := parseArgs(`{"url":"https://example.com","headers":{"X-Test":"ok"}}`)
	if err := validateToolInputs("http_request", tools["http_request"].parameters, args); err != nil {
		t.Fatal(err)
	}
}

func TestStaleGateRetryPreservesOtherDuplicateChecks(t *testing.T) {
	history := newBoundedToolCallHistory(2)
	history.observe("write_file", "first")
	history.observe("write_file", "second")
	history.allowRetry("write_file", "first")
	if history.observe("write_file", "first") != 1 || history.observe("write_file", "second") != 2 {
		t.Fatal("retry affected an unrelated action")
	}
	if history.observe("write_file", "first") != 2 || len(history.order) != 2 {
		t.Fatal("retry did not preserve bounded history")
	}
}

func TestAuditTargetsIncludeBothEndpointsAndIgnoreDecoys(t *testing.T) {
	for _, item := range []struct{ tool, src, dst string }{
		{"move_file", "from", "to"}, {"copy_file", "from", "to"},
		{"split_dump", "path", "outDir"}, {"csv_to_sql", "path", "outPath"},
	} {
		action := auditAction{WorkspaceID: "abc", Tool: item.tool, Args: map[string]any{
			item.src: " original.csv", item.dst: "out\\file", "url": "https://decoy.example", "content": "private",
		}}
		if got := action.summary(); got != `Folder abc · " original.csv" → "out\\file"` || strings.Contains(got, "private") {
			t.Fatalf("%s summary = %q", item.tool, got)
		}
	}
}

func TestListDirAcceptsTrailingSeparatorWithoutCleaningTraversal(t *testing.T) {
	ws, root := openApprovalWorkspace(t)
	if err := os.Mkdir(filepath.Join(root, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "one.txt"), []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	tools, _ := (&Service{ws: ws}).buildTools()
	result, err := tools["list_dir"].run(map[string]any{"path": "src/"})
	if err != nil || !strings.Contains(result, "src/one.txt") {
		t.Fatalf("list_dir(src/) = %q, %v", result, err)
	}
	for _, path := range []string{"/", "../", "src/../"} {
		if _, err := tools["list_dir"].run(map[string]any{"path": path}); err == nil {
			t.Fatalf("list_dir accepted unsafe directory %q", path)
		}
	}
}
