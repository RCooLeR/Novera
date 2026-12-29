package workspace

import (
	"context"
	"path/filepath"
	"strings"
)

const maxDiagnostics = 2000

// Diagnostic is one static finding (a TODO-style marker or a merge conflict).
type Diagnostic struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"` // error | warning | info
	Kind     string `json:"kind"`     // TODO | FIXME | HACK | XXX | conflict
	Message  string `json:"message"`
}

// DiagnosticsResult is the outcome of a static workspace scan.
type DiagnosticsResult struct {
	Items     []Diagnostic `json:"items"`
	FileCount int          `json:"fileCount"`
	Skipped   int          `json:"skipped,omitempty"`
	Truncated bool         `json:"truncated"`
}

// Diagnostics scans workspace text files for TODO/FIXME/HACK/XXX markers and
// merge-conflict markers. Deterministic, bounded, no compiler/network.
func (s *Service) Diagnostics(ctx context.Context) (DiagnosticsResult, error) {
	return DiagnosticsFiltered(ctx, s, nil)
}

// DiagnosticsFiltered applies allow before opening a file for diagnostics.
func DiagnosticsFiltered(ctx context.Context, s *Service, allow func(root, rel string) bool) (DiagnosticsResult, error) {
	result := DiagnosticsResult{Items: []Diagnostic{}}
	files := map[string]bool{}
	skipped, err := s.scanText(ctx, allow, func(rel, text string) error {
		lineNo := 0
		for line := range strings.SplitSeq(text, "\n") {
			if lineNo%256 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			lineNo++
			start := strings.TrimLeft(line, " \t")
			// Only the unambiguous conflict markers (start/end) — never "======="
			// alone, which legitimately appears in Markdown/comments.
			if strings.HasPrefix(start, "<<<<<<<") || strings.HasPrefix(start, ">>>>>>>") {
				result.add(Diagnostic{Path: rel, Line: lineNo, Column: 1, Severity: "error", Kind: "conflict", Message: clipRunes(strings.TrimRight(line, "\r"), 200)}, files)
			} else if loc := markerRe.FindStringSubmatchIndex(line); loc != nil {
				// loc[2]:loc[3] is the marker word (capture group 1).
				kind := strings.Clone(line[loc[2]:loc[3]])
				sev := "info"
				if kind == "FIXME" || kind == "XXX" {
					sev = "warning"
				}
				result.add(Diagnostic{
					Path:     rel,
					Line:     lineNo,
					Column:   editorColumn(line[:loc[2]]),
					Severity: sev,
					Kind:     kind,
					Message:  clipRunes(strings.TrimSpace(line[loc[2]:]), 200),
				}, files)
			}
			if len(result.Items) >= maxDiagnostics {
				result.Truncated = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return DiagnosticsResult{}, err
	}
	result.Skipped = skipped
	result.FileCount = len(files)
	return result, nil
}

func (r *DiagnosticsResult) add(d Diagnostic, files map[string]bool) {
	r.Items = append(r.Items, d)
	files[d.Path] = true
}

func clipRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	count := 0
	for end := range s {
		if count == max {
			return strings.Clone(s[:end])
		}
		count++
	}
	// Lines come from a shared whole-file string. Detach even a short snippet:
	// retaining a few characters must not keep an entire 1 MiB source alive.
	return strings.Clone(s)
}
