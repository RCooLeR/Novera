package gitsvc

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDiffRefusesMixedAndLegacyEncodingsOnEitherSide(t *testing.T) {
	for _, item := range []struct{ name, old, next string }{
		{"legacy to utf8", "legacy \xe9\n", "valid café\n"},
		{"utf8 to legacy", "valid café\n", "legacy \xe8\n"},
		{"mixed byte encodings", "valid Ω\n", "valid Ω and legacy \xff\n"},
	} {
		t.Run(item.name, func(t *testing.T) {
			svc, git := reviewedGitFixture(t)
			writeReviewedFixture(t, svc, "text.txt", item.old)
			git("add", "text.txt")
			git("commit", "-m", "Initial text")
			writeReviewedFixture(t, svc, "text.txt", item.next)
			for _, staged := range []bool{false, true} {
				if staged {
					git("add", "text.txt")
				}
				diff, err := svc.Diff("text.txt", "", staged)
				if err != nil || diff.Message != nonUTF8Diff || diff.OldText != "" || diff.NewText != "" {
					t.Fatalf("unsafe text reached JSON bridge (staged=%v): %+v, %v", staged, diff, err)
				}
				for _, path := range []string{"", "text.txt"} {
					patch, err := svc.UnifiedDiff(path)
					if err == nil || patch != "" || !strings.Contains(err.Error(), "non-UTF-8") {
						t.Fatalf("unsafe patch reached bridge: %q, %v", patch, err)
					}
				}
			}
		})
	}
}

func TestDiffPreservesValidUTF8WithoutGuessingAnotherEncoding(t *testing.T) {
	svc, git := reviewedGitFixture(t)
	old, next := "Привіт café Ω\n", "Вітаю café 🚀\n"
	writeReviewedFixture(t, svc, "text.txt", old)
	git("add", "text.txt")
	git("commit", "-m", "Initial text")
	writeReviewedFixture(t, svc, "text.txt", next)
	for _, staged := range []bool{false, true} {
		if staged {
			git("add", "text.txt")
		}
		diff, err := svc.Diff("text.txt", "", staged)
		if err != nil || diff.Message != "" || diff.OldText != old || diff.NewText != next {
			t.Fatalf("UTF-8 diff changed bytes: %+v, %v", diff, err)
		}
	}
}

func TestBoundedUTF8DiffDoesNotHideInvalidBytesAsACutRune(t *testing.T) {
	for _, value := range []string{"aaa\xe9", "aaa\xe9\nxx", "Ω valid \xff tail", "aaa\x80"} {
		if text, err := boundedUTF8Diff(value, 4, true); err == nil || text != "" {
			t.Fatalf("invalid bytes were silently repaired or omitted: %q, %v", text, err)
		}
	}
	for _, value := range []string{"aaa🚀tail", "aaa🚀", "abcde\xe2\x80"} {
		text, err := boundedUTF8Diff(value, 4, true)
		if err != nil || !utf8.ValidString(text) || !strings.Contains(text, "diff truncated") || strings.Contains(text, "�") {
			t.Fatalf("safe bounded UTF-8 = %q, %v", text, err)
		}
	}
}

func TestUnifiedDiffRejectsLegacyBytesAtAcquisitionBoundary(t *testing.T) {
	svc := testGitService(t)
	t.Setenv("NOVERA_GIT_DIFF_MODE", "legacy-boundary")
	text, err := svc.UnifiedDiff("")
	if err == nil || text != "" || !strings.Contains(err.Error(), "non-UTF-8") {
		t.Fatalf("legacy boundary was presented as safe UTF-8: %q, %v", text, err)
	}
}
