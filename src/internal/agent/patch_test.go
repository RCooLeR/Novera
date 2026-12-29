package agent

import "testing"

func TestApplyPatchMultiHunk(t *testing.T) {
	content := "line1\nline2\nline3\nline4\nline5\n"
	// Two hunks: change line2, and change line4 (line numbers intentionally off
	// to prove content-anchored matching).
	patch := "" +
		"@@ -1,3 +1,3 @@\n" +
		" line1\n" +
		"-line2\n" +
		"+line2-changed\n" +
		" line3\n" +
		"@@ -100,3 +100,3 @@\n" +
		" line3\n" +
		"-line4\n" +
		"+line4-changed\n" +
		" line5\n"

	hunks, err := parseUnifiedHunks(patch)
	if err != nil {
		t.Fatal(err)
	}
	if len(hunks) != 2 {
		t.Fatalf("want 2 hunks, got %d", len(hunks))
	}
	got, err := applyHunks(content, hunks)
	if err != nil {
		t.Fatal(err)
	}
	want := "line1\nline2-changed\nline3\nline4-changed\nline5\n"
	if got != want {
		t.Errorf("apply mismatch:\n got %q\nwant %q", got, want)
	}
}

func TestApplyPatchAmbiguousAndMissing(t *testing.T) {
	// Ambiguous: the anchor occurs twice.
	dupe := "x\nx\n"
	h, _ := parseUnifiedHunks("@@ -1 +1 @@\n-x\n+y\n")
	if _, err := applyHunks(dupe, h); err == nil {
		t.Error("expected ambiguous-match error")
	}
	// Missing: anchor not present.
	if _, err := applyHunks("nothing here\n", h); err == nil {
		t.Error("expected no-match error")
	}
}

func TestParseUnifiedHunksEmpty(t *testing.T) {
	if _, err := parseUnifiedHunks("not a diff\n"); err == nil {
		t.Error("expected error for a patch with no hunks")
	}
}

func TestPatchLineBoundariesAndCRLF(t *testing.T) {
	for _, tc := range []struct{ content, patch, want string }{
		{"--value\r\nnext\r\n", "--- a\n+++ b\n@@\n---value\n+++value\n next\n", "++value\r\nnext\r\n"},
		{"x\r\ny\r\n", "@@\r\n-x\r\n+first\r\n+second\r\n", "first\r\nsecond\r\ny\r\n"},
		{"before\nmiddle\nafter", "@@\n-middle\n", "before\nafter"},
		{"before\nlast", "@@\n-last\n", "before"},
	} {
		hunks, err := parseUnifiedHunks(tc.patch)
		if err != nil {
			t.Fatal(err)
		}
		got, err := applyHunks(tc.content, hunks)
		if err != nil || got != tc.want {
			t.Fatalf("got %q (%v), want %q", got, err, tc.want)
		}
	}
	h, _ := parseUnifiedHunks("@@\n-foo\n+replacement\n")
	if _, err := applyHunks("prefix foo\nfoobar\n", h); err == nil {
		t.Fatal("accepted a fragment")
	}
}

func TestToolValidationRejectsImplicitEmptyWritesAndMultilineCommands(t *testing.T) {
	s := &Service{}
	tools, _ := s.buildTools()
	for _, bad := range []map[string]any{{"path": "a"}, {"path": "a", "content": false}} {
		if err := validateToolInputs("write_file", tools["write_file"].parameters, bad); err == nil {
			t.Fatal("accepted missing or non-string contents")
		}
	}
	if err := validateToolInputs("write_file", tools["write_file"].parameters, map[string]any{"path": "a", "content": ""}); err != nil {
		t.Fatal(err)
	}
	if err := validateToolInputs("run_command", tools["run_command"].parameters, map[string]any{"command": "one\ntwo"}); err == nil {
		t.Fatal("accepted multiline command")
	}
}
