package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestScansReportExclusionsAndEditorColumns(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	writeFixture(t, root, "node_modules/skip.go")
	for name, data := range map[string]string{
		"file.txt": "🧭 TODO: marker", "binary.dat": "a\x00b",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	search, err := s.Search(t.Context(), "todo", false)
	if err != nil || len(search.Matches) != 1 || search.Matches[0].Column != 4 || search.Skipped != 2 {
		t.Fatalf("search=%+v, err=%v", search, err)
	}
	diagnostics, err := s.Diagnostics(t.Context())
	if err != nil || len(diagnostics.Items) != 1 || diagnostics.Items[0].Column != 4 || diagnostics.Skipped != 2 {
		t.Fatalf("diagnostics=%+v, err=%v", diagnostics, err)
	}
}

func TestScansStopBeforeReturningPartialOrSupersededResults(t *testing.T) {
	root := t.TempDir()
	s := openTransformTestWorkspace(t, root)
	writeFixture(t, root, "a.go")
	writeFixture(t, root, "b.go")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result, err := SearchFiltered(ctx, s, "package", false, func(_, _ string) bool {
		cancel()
		return true
	})
	if !errors.Is(err, context.Canceled) || len(result.Matches) != 0 {
		t.Fatalf("partial search=%+v, err=%v", result, err)
	}
	if _, err := s.ListAllFiles(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("list after cancellation: %v", err)
	}
	_, err = DiagnosticsFiltered(t.Context(), s, func(_, _ string) bool {
		s.Close()
		return true
	})
	if !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("diagnostics after workspace switch: %v", err)
	}
}

func TestMatchPreviewUsesOriginalRunesNearALateHit(t *testing.T) {
	prefix := strings.Repeat("🧭K", 360)
	result := matchPreview(prefix+"Found"+strings.Repeat("x", 500), strings.ToLower(prefix))
	if !strings.HasPrefix(result, "…"+strings.Repeat("🧭K", 20)+"Found") || utf8.RuneCountInString(result) != maxMatchLineRunes {
		t.Fatal("preview did not preserve the original characters around a late match")
	}
}
