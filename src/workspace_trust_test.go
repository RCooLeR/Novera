package main

import (
	"strings"
	"testing"

	"novera/internal/workspace"
)

func TestTrustPathLabel(t *testing.T) {
	if got := trustPathLabel("folder/\u202eproject\u200b\nYes"); got != "\"folder/\\u202eproject\\u200b\\nYes\"" {
		t.Fatalf("unescaped trust label %q", got)
	}
	end := strings.Repeat("界", 160)
	got := trustPathLabel("/work/" + strings.Repeat("dir/", 250) + end)
	if !strings.HasPrefix(got, "\"/work/") || !strings.HasSuffix(got, "\" … \""+end+"\"") {
		t.Fatalf("ambiguous shortened label %q", got)
	}
}

func TestWorkspaceTrustReview(t *testing.T) {
	ws := workspace.New()
	if _, err := ws.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	root, _ := workspace.ApprovalWorkspaceIdentity(ws)
	var review workspaceTrustReview
	var replies []trustResult
	begin := func(id string) func(bool) {
		return review.begin(ws, trustResult{Root: root, RequestID: id}, func(result trustResult) {
			replies = append(replies, result)
		})
	}
	cancel := begin("cancel")
	if begin("duplicate") != nil || len(replies) != 1 || replies[0].Trusted {
		t.Fatal("overlapping prompts must be rejected")
	}
	cancel(false)
	cancel(true)
	if len(replies) != 2 || replies[1].Trusted {
		t.Fatal("a closed prompt must not grant trust")
	}
	late := begin("old")
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	late(true)
	if len(replies) != 3 || replies[2].Trusted {
		t.Fatal("reopening the same folder must invalidate a pending review")
	}
	begin("current")(true)
	if len(replies) != 4 || !replies[3].Trusted {
		t.Fatal("current native confirmation did not grant trust")
	}
}

func TestParseTrustRequest(t *testing.T) {
	valid := map[string]any{"requestId": "review-1", "root": "/work/ folder"}
	for _, raw := range []any{valid, []any{valid}} {
		if got, ok := parseTrustRequest(raw); !ok || got.Trusted || got.Root != "/work/ folder" || got.RequestID != "review-1" {
			t.Fatalf("unexpected trust request: %#v", got)
		}
	}
	for _, raw := range []any{
		nil, []any{valid, valid}, map[string]any{"requestId": "a"},
		map[string]any{"requestId": 1, "root": "/work"},
		map[string]any{"requestId": "a", "root": "/work", "trusted": true},
	} {
		if _, ok := parseTrustRequest(raw); ok {
			t.Fatal("accepted malformed request or renderer-supplied decision")
		}
	}
}
