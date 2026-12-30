package agent

import (
	"fmt"
	"strings"
)

// patchHunk is one diff hunk reduced to the exact text it expects to find
// (`before` = context + removed lines) and the text to put in its place
// (`after` = context + added lines).
type patchHunk struct {
	removedAll bool
	before     string
	after      string
}

// parseUnifiedHunks parses the hunks of a unified diff body. It ignores the
// ---/+++ file headers before the first hunk and the @@ line
// numbers (models routinely get them wrong); each hunk is reduced to before/
// after text so the applier can anchor by content instead of by offset.
func parseUnifiedHunks(diff string) ([]patchHunk, error) {
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	// A trailing newline in the patch yields a spurious empty final element;
	// drop one so it isn't mistaken for a blank context line on the last hunk.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	var hunks []patchHunk
	var before, after []string
	inHunk := false
	flush := func() {
		if inHunk {
			hunks = append(hunks, patchHunk{removedAll: len(after) == 0, before: strings.Join(before, "\n"), after: strings.Join(after, "\n")})
		}
		before, after = nil, nil
	}
	for _, ln := range lines {
		switch {
		case strings.HasPrefix(ln, "@@"):
			flush()
			inHunk = true
		case inHunk && (strings.HasPrefix(ln, "diff ") || strings.HasPrefix(ln, "index ")):
			return nil, fmt.Errorf("apply one file per patch")
		case inHunk && strings.HasPrefix(ln, "\\"):
			return nil, fmt.Errorf("unsupported patch marker; use apply_edit for final newline changes")
		case !inHunk:
			// preamble before the first hunk — ignore
		case strings.HasPrefix(ln, "+"):
			after = append(after, ln[1:])
		case strings.HasPrefix(ln, "-"):
			before = append(before, ln[1:])
		case strings.HasPrefix(ln, " "):
			ctx := ln[1:]
			before = append(before, ctx)
			after = append(after, ctx)
		case ln == "":
			// A blank context line whose leading space was dropped (common in
			// model-produced diffs): treat as empty context on both sides.
			before = append(before, "")
			after = append(after, "")
		default:
			// Unexpected prefix; be lenient and treat the whole line as context.
			before = append(before, ln)
			after = append(after, ln)
		}
	}
	flush()
	if len(hunks) == 0 {
		return nil, fmt.Errorf("no @@ hunks found in the patch")
	}
	return hunks, nil
}

// applyHunks applies hunks to content sequentially. Each hunk's `before` text
// must occur exactly once in the current content (anchoring by content, not line
// numbers); it is replaced by `after`. Later hunks see the result of earlier
// ones, so overlapping edits still resolve in order.
func applyHunks(content string, hunks []patchHunk) (string, error) {
	original := content
	for i, h := range hunks {
		if h.before == "" {
			return "", fmt.Errorf("hunk %d needs surrounding context", i+1)
		}
		oldText := matchLineEndings(content, h.before)
		after := matchLineEndings(content, h.after)
		match := -1
		for start := 0; start < len(content); {
			index := strings.Index(content[start:], oldText)
			if index < 0 {
				break
			}
			index += start
			end := index + len(oldText)
			if (index == 0 || content[index-1] == '\n') &&
				(end == len(content) || content[end] == '\n' || strings.HasPrefix(content[end:], "\r\n")) {
				if match >= 0 {
					return "", fmt.Errorf("hunk %d is ambiguous, include more context", i+1)
				}
				match = index
			}
			start = index + 1
		}
		if match < 0 {
			return "", fmt.Errorf("hunk %d did not match complete lines in the current file", i+1)
		}
		end := match + len(oldText)
		if h.removedAll {
			switch {
			case strings.HasPrefix(content[end:], "\r\n"):
				end += 2
			case strings.HasPrefix(content[end:], "\n"):
				end++
			case end == len(content) && match > 0:
				match--
				if match > 0 && content[match-1] == '\r' {
					match--
				}
			}
		}
		content = content[:match] + after + content[end:]
	}
	if content == original {
		return "", fmt.Errorf("patch would leave the file unchanged")
	}
	return content, nil
}

// Use a consistent file's line endings for snippets sent through a provider.
// Preserve explicit byte choices for files that already mix conventions.
func matchLineEndings(content, snippet string) string {
	if !strings.Contains(snippet, "\n") {
		return snippet
	}
	if !strings.Contains(content, "\r\n") {
		return strings.ReplaceAll(snippet, "\r\n", "\n")
	}
	if strings.Count(content, "\n") != strings.Count(content, "\r\n") {
		return snippet
	}
	return strings.ReplaceAll(strings.ReplaceAll(snippet, "\r\n", "\n"), "\n", "\r\n")
}
