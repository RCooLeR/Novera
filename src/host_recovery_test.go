package main

import (
	"errors"
	"strings"
	"testing"
	"time"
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

func TestStagedReviewOwnsTheCloseDecision(t *testing.T) {
	now := time.Now()
	gate := deterministicNativeCloseGate(&now, "first", "next")
	gate.requestClose()
	if gate.holdForStagedReview("other") || !gate.holdForStagedReview("first") {
		t.Fatal("review did not require the current request")
	}
	if gate.resolve("first", false) != nativeCloseStale || gate.finishRecovery("first", false) {
		t.Fatal("renderer replay or cancel authorized an exit")
	}
	if allowed, req := gate.requestClose(); allowed || req == nil || !gate.holdForStagedReview(req.Nonce) {
		t.Fatal("cancel did not permit a fresh prompt")
	}
	if gate.finishRecovery("first", true) || !gate.finishRecovery("next", true) {
		t.Fatal("only the latest prompt may grant a close")
	}
	message := stagedReviewMessage([]string{"a\nname", "b"})
	if !strings.Contains(message, `"a\nname"`) || !strings.Contains(message, `"b"`) {
		t.Fatalf("misleading file list %q", message)
	}
}

func TestHostErrorCategoryOmitsPrivateText(t *testing.T) {
	if hostFailureKind(errors.New("WebView2 failed: private")) != "webview2" ||
		hostFailureKind(errors.New("panic error: private")) != "panic" ||
		hostFailureKind(errors.New("private")) != "desktop" {
		t.Fatal("unexpected host error category")
	}
}
