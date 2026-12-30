package analyze

import (
	"bytes"
	"context"
	"fmt"
	"sort"

	"novera/internal/bigfile/asciifold"
)

func processWindow(ctx context.Context, summary *Summary, tables map[tableIdentity]*Table, regionCount *int, boundaries *regionBoundaryState, window, scratch []byte, windowStart int64, processLimit int, st maskState) (maskState, []byte, error) {
	if windowStart == 0 {
		// The lookahead retains the opening banner until it can be classified.
		st.strings = DetectStringMode(window)
	}
	boundaries.values = boundaries.values[:0]
	scan, nextState, err := maskSQLLiteralsAndComments(ctx, window, scratch, st, processLimit, &boundaries.values, windowStart)
	if err != nil {
		return st, scan, err
	}
	summary.DefinerCount += nextState.versionedDefiners - st.versionedDefiners
	if processLimit > len(scan) {
		processLimit = len(scan)
	}
	if processLimit < 0 {
		processLimit = 0
	}
	// Keep raw byte offsets intact while allowing CREATE or INSERT directly
	// after a UTF-8 BOM to satisfy keyword-boundary checks.
	if windowStart == 0 && bytes.HasPrefix(scan, []byte("\xef\xbb\xbf")) {
		copy(scan[:3], "   ")
	}
	candidates := &boundaries.candidates
	// Header recognition intentionally includes raw comments and strings.
	// Probe for the least common letter before searching ordinary data.
	if !summary.MysqldumpHeader && (bytes.IndexByte(window, 'q') >= 0 || bytes.IndexByte(window, 'Q') >= 0) && indexFold(window, "mysql", 0) >= 0 {
		if match := mysqldumpRe.FindIndex(window); matchStartsBeforeLimit(match, processLimit) {
			summary.MysqldumpHeader = true
		}
	}

	// INSERT/REPLACE is the hot path on data dumps: a fast ASCII fold scan plus
	// a strict MySQL prefix parser. Both keyword boundaries are checked before
	// accepting a match, so identifier substrings cannot invent table ranges.
	for _, verb := range []struct {
		word string
		kind RegionKind
	}{
		{word: "insert", kind: RegionInsert},
		{word: "replace", kind: RegionReplace},
	} {
		for pos := 0; pos < processLimit; {
			if err := ctx.Err(); err != nil {
				return st, scan, err
			}
			k := indexKeyword(scan, verb.word, pos, boundaries.values)
			if k < 0 || k >= processLimit {
				break
			}
			ref, end, ok, err := parseDataStatement(scan, k, verb.word)
			if err != nil {
				return st, scan, err
			}
			if ok {
				database, name, err := boundaries.normalizeTableReference(window, ref)
				if err != nil {
					return st, scan, err
				}
				offset := windowStart + int64(k)
				candidates.add(regionCandidate{database: database, table: name, kind: verb.kind, offset: offset})
				pos = end
			} else {
				pos = k + 1
			}
		}
	}

	// Rarer statements: only run the precise regex when its keyword is present
	// in the window (a cheap fold scan), so INSERT-only windows skip them all.
	if indexKeyword(scan, "create", 0, boundaries.values) >= 0 {
		for searchAt := 0; searchAt < len(scan); {
			if err := ctx.Err(); err != nil {
				return st, scan, err
			}
			match := createTableRe.FindSubmatchIndex(scan[searchAt:])
			if match == nil {
				break
			}
			matchStart := searchAt + match[0]
			if matchStart >= processLimit {
				break
			}
			if !hasKeywordBoundaries(scan, matchStart, len("create")) {
				searchAt = nextRegexSearchOffset(searchAt, match)
				continue
			}
			// Do not finalize an apparently unqualified first segment while its
			// following byte is outside the bounded lookahead. A distant `.table`
			// must fail closed instead of being retained under the database name.
			end := searchAt + match[1]
			if end < len(scan) && !isSQLSpace(scan[end]) && scan[end] != '(' && scan[end] != '.' && scan[end] != ';' {
				return st, scan, fmt.Errorf("%w at byte %d", ErrUnresolvedStatementPrefix, windowStart+int64(matchStart))
			}
			afterName := skipSQLSpace(scan, end)
			if afterName >= len(scan) || scan[afterName] == '.' {
				searchAt = nextRegexSearchOffset(searchAt, match)
				continue
			}
			ref := parsedTableRef{tableStart: searchAt + match[4], tableEnd: searchAt + match[5]}
			// The optional IF NOT EXISTS group can backtrack to a bare IF
			// when the actual target is unsupported or beyond lookahead.
			if bytes.EqualFold(scan[ref.tableStart:ref.tableEnd], []byte("if")) {
				return st, scan, fmt.Errorf("%w at byte %d", ErrUnresolvedStatementPrefix, windowStart+int64(matchStart))
			}
			if match[2] >= 0 {
				ref.databaseStart = searchAt + match[2]
				ref.databaseEnd = searchAt + match[3]
				ref.qualified = true
			}
			database, name, err := boundaries.normalizeTableReference(window, ref)
			if err != nil {
				return st, scan, err
			}
			offset := windowStart + int64(matchStart)
			candidates.add(regionCandidate{database: database, table: name, kind: RegionCreate, offset: offset})
			searchAt = nextRegexSearchOffset(searchAt, match)
		}
	}
	if indexKeyword(scan, "definer", 0, boundaries.values) >= 0 {
		for searchAt := 0; searchAt < len(scan); {
			if err := ctx.Err(); err != nil {
				return st, scan, err
			}
			match := definerRe.FindIndex(scan[searchAt:])
			if match == nil || searchAt+match[0] >= processLimit {
				break
			}
			matchStart := searchAt + match[0]
			if !hasKeywordBoundaries(scan, matchStart, len("definer")) {
				searchAt = nextRegexSearchOffset(searchAt, match)
				continue
			}
			summary.DefinerCount++
			searchAt = nextRegexSearchOffset(searchAt, match)
		}
	}
	if indexKeyword(scan, "char", 0, boundaries.values) >= 0 { // CHARSET or CHARACTER SET
		for searchAt := 0; searchAt < len(scan); {
			if err := ctx.Err(); err != nil {
				return st, scan, err
			}
			match := charsetRe.FindSubmatchIndex(scan[searchAt:])
			if match == nil || searchAt+match[0] >= processLimit {
				break
			}
			matchStart := searchAt + match[0]
			wordLen := len("charset")
			if matchFold(scan, matchStart, "default") {
				wordLen = len("default")
			} else if matchFold(scan, matchStart, "character") {
				wordLen = len("character")
			}
			if !hasKeywordBoundaries(scan, matchStart, wordLen) {
				searchAt = nextRegexSearchOffset(searchAt, match)
				continue
			}
			name, err := normalizeStatsName(window[searchAt+match[2] : searchAt+match[3]])
			if err != nil {
				return st, scan, err
			}
			if name != "" {
				if err := incrementNamedCount(summary.Charsets, name, LimitCharsetNames, MaxDistinctCharsetNames); err != nil {
					return st, scan, err
				}
			}
			searchAt = nextRegexSearchOffset(searchAt, match)
		}
	}
	if indexKeyword(scan, "collate", 0, boundaries.values) >= 0 {
		for searchAt := 0; searchAt < len(scan); {
			if err := ctx.Err(); err != nil {
				return st, scan, err
			}
			match := collationRe.FindSubmatchIndex(scan[searchAt:])
			if match == nil || searchAt+match[0] >= processLimit {
				break
			}
			matchStart := searchAt + match[0]
			if !hasKeywordBoundaries(scan, matchStart, len("collate")) {
				searchAt = nextRegexSearchOffset(searchAt, match)
				continue
			}
			name, err := normalizeStatsName(window[searchAt+match[2] : searchAt+match[3]])
			if err != nil {
				return st, scan, err
			}
			if name != "" {
				if err := incrementNamedCount(summary.Collations, name, LimitCollationNames, MaxDistinctCollationNames); err != nil {
					return st, scan, err
				}
			}
			searchAt = nextRegexSearchOffset(searchAt, match)
		}
	}
	if err := resolveRegionBoundaries(scan[:processLimit], window[:processLimit], windowStart, *candidates, boundaries, tables, regionCount); err != nil {
		return st, scan, err
	}
	// Reuse the per-window slice without retaining old table names.
	for i, list := range candidates {
		clear(list)
		candidates[i] = list[:0]
	}
	// Return the masked buffer so the caller can reuse it as scratch, and the
	// lexer state at processLimit so the next window resumes mid-literal correctly.
	return nextState, scan, nil
}

func nextRegexSearchOffset(searchAt int, match []int) int {
	if len(match) < 2 || match[1] <= 0 {
		return searchAt + 1
	}
	return searchAt + match[1]
}

func incrementNamedCount(counts map[string]int, name string, kind LimitKind, limit int) error {
	if count, ok := counts[name]; ok {
		counts[name] = count + 1
		return nil
	}
	if len(counts) >= limit {
		return &LimitError{Kind: kind, Limit: limit, Observed: len(counts) + 1}
	}
	counts[name] = 1
	return nil
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 32
	}
	return c
}

// indexFold returns the index >= from of the first case-insensitive ASCII match
// of word (which must be lowercase) in b, or -1.
func indexFold(b []byte, word string, from int) int {
	if from > len(b) {
		return -1
	}
	if i := asciifold.IndexFolded(b[from:], []byte(word)); i >= 0 {
		return from + i
	}
	return -1
}

// indexKeyword looks for an ASCII word in the masked window. No letter
// occurs inside a value run, so a keyword cannot straddle either edge.
func indexKeyword(b []byte, word string, from int, runs []valueRun) int {
	if from > 0 && len(runs) > 0 {
		first := sort.Search(len(runs), func(i int) bool { return runs[i].end > from })
		runs = runs[first:]
	}
	for _, run := range runs {
		if from < run.start {
			if at := indexFold(b[:run.start], word, from); at >= 0 {
				return at
			}
		}
		from = run.end
	}
	return indexFold(b, word, from)
}
