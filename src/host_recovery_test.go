package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"novera/internal/workspace"
)

func TestEndSessionReadsOnlyTheFastDirtyState(t *testing.T) {
	s := &Shell{}
	var checked bool
	staged := func() bool { checked = true; return true }
	if _, handled := s.queryEndSession(0x10, staged); handled || checked {
		t.Fatal("ordinary close must follow the renderer handshake")
	}
	if code, handled := s.queryEndSession(queryEndSession, staged); !handled || code != 0 {
		t.Fatal("staged edits must veto session end")
	}
	s.SetUnsavedResources(true)
	if code, handled := s.queryEndSession(queryEndSession, func() bool { return false }); !handled || code != 0 {
		t.Fatal("dirty resources must veto session end")
	}
	s.SetUnsavedResources(false)
	if _, handled := s.queryEndSession(queryEndSession, func() bool { return false }); handled {
		t.Fatal("clean session bypassed normal Windows handling")
	}
}

func TestEditReviewOwnsTheCloseDecision(t *testing.T) {
	now := time.Now()
	gate := deterministicNativeCloseGate(&now, "first", "next")
	gate.requestClose()
	if gate.holdForEditReview("other") || !gate.holdForEditReview("first") {
		t.Fatal("review did not require the current request")
	}
	if gate.resolve("first", false) != nativeCloseStale || gate.finishRecovery("first", false) {
		t.Fatal("renderer replay or cancel authorized an exit")
	}
	if allowed, req := gate.requestClose(); allowed || req == nil || !gate.holdForEditReview(req.Nonce) {
		t.Fatal("cancel did not permit a fresh prompt")
	}
	if gate.finishRecovery("first", true) || !gate.finishRecovery("next", true) {
		t.Fatal("only the latest prompt may grant a close")
	}
	edits := retainedEdits{staged: []string{"a\nname", "b"}}
	message := edits.message()
	if !edits.pending() || edits.matches(retainedEdits{}) {
		t.Fatal("large-file edits did not require review")
	}
	if !strings.Contains(message, `"a\nname"`) || !strings.Contains(message, `"b"`) {
		t.Fatalf("misleading file list %q", message)
	}
}

func TestCloseReviewRetainsDraftsAcrossRendererReload(t *testing.T) {
	ws := workspace.New()
	info, err := ws.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recovery := workspace.NewDraftRecovery(ws)
	store := func(content string) {
		t.Helper()
		snapshot, err := recovery.Begin(info.Root)
		if err != nil {
			t.Fatal(err)
		}
		draft := workspace.RecoveryDraft{Path: "notes.txt", Revision: "base", Content: content}
		if ok, err := recovery.Store(snapshot.Lease, 1, []workspace.RecoveryDraft{draft}); !ok || err != nil {
			t.Fatalf("store = %v, %v", ok, err)
		}
	}
	if reviewRetainedEdits(ws, nil).pending() {
		t.Fatal("clean workspace asked to discard edits")
	}
	store("first draft")
	edits := reviewRetainedEdits(ws, nil)
	if !edits.pending() || !edits.matches(reviewRetainedEdits(ws, nil)) {
		t.Fatal("unattached text draft did not require review")
	}
	combined := retainedEdits{drafts: edits.drafts, staged: []string{"large.txt"}}
	message := combined.message()
	if !strings.Contains(message, "text draft") || !strings.Contains(message, "large.txt") ||
		strings.Contains(message, "first draft") || edits.matches(combined) {
		t.Fatal("combined review must distinguish the retained resources without exposing draft contents")
	}
	store("later draft")
	if edits.matches(reviewRetainedEdits(ws, nil)) {
		t.Fatal("a discard decision for the previous renderer covered new text")
	}
}

func TestHostErrorCategoryOmitsPrivateText(t *testing.T) {
	if hostFailureKind(errors.New("WebView2 failed: private")) != "webview2" ||
		hostFailureKind(errors.New("panic error: private")) != "panic" ||
		hostFailureKind(errors.New("private")) != "desktop" {
		t.Fatal("unexpected host error category")
	}
}
