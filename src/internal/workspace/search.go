package workspace

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxSearchMatches   = 2000
	maxSearchFileBytes = 1 << 20
	maxMatchLineRunes  = 400
)

// SearchMatch is one matching line.
type SearchMatch struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`   // 1-based
	Column int    `json:"column"` // 1-based, UTF-16 code units
	Text   string `json:"text"`
}

// SearchResult is the outcome of a workspace text search.
type SearchResult struct {
	Matches   []SearchMatch `json:"matches"`
	FileCount int           `json:"fileCount"`
	Skipped   int           `json:"skipped,omitempty"`
	Truncated bool          `json:"truncated"`
}

// Search does a literal substring search across workspace files (skipping
// heavy/build dirs, binaries, and oversized files), returning capped matches.
func (s *Service) Search(ctx context.Context, query string, caseSensitive bool) (SearchResult, error) {
	return SearchFiltered(ctx, s, query, caseSensitive, nil)
}

// SearchFiltered applies allow to each workspace-relative path before opening
// the file. A nil predicate preserves the interactive search behavior.
func SearchFiltered(ctx context.Context, s *Service, query string, caseSensitive bool, allow func(root, rel string) bool) (SearchResult, error) {
	q := strings.TrimSpace(query)
	result := SearchResult{Matches: []SearchMatch{}}
	if q == "" {
		return result, nil
	}
	needle := q
	if !caseSensitive {
		needle = strings.ToLower(q)
	}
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
			hay := line
			if !caseSensitive {
				hay = strings.ToLower(line)
			}
			idx := strings.Index(hay, needle)
			if idx < 0 {
				continue
			}
			text := matchPreview(strings.TrimRight(line, "\r"), hay[:idx])
			result.Matches = append(result.Matches, SearchMatch{
				Path: rel,
				Line: lineNo,
				// idx indexes hay (possibly lowercased); slicing hay is always
				// valid, whereas line[:idx] can split a rune / overrun when
				// case-folding changed the byte length.
				Column: editorColumn(hay[:idx]),
				Text:   text,
			})
			files[rel] = true
			if len(result.Matches) >= maxSearchMatches {
				result.Truncated = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return SearchResult{}, err
	}
	result.Skipped = skipped
	result.FileCount = len(files)
	return result, nil
}

// Keep the match visible even in minified files. Case conversion can change
// byte lengths, so translate the folded prefix back to a rune position.
func matchPreview(line, prefix string) string {
	const contextRunes = 40
	if len(line) <= maxMatchLineRunes || len(prefix) <= contextRunes {
		return clipRunes(line, maxMatchLineRunes)
	}
	start := utf8.RuneCountInString(prefix) - contextRunes
	if start <= 0 {
		return clipRunes(line, maxMatchLineRunes)
	}
	for index := range line {
		if start == 0 {
			return "…" + clipRunes(line[index:], maxMatchLineRunes-1)
		}
		start--
	}
	return clipRunes(line, maxMatchLineRunes)
}
