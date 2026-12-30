package search

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"regexp/syntax"
	"slices"
	"unicode"
	"unicode/utf8"

	"novera/internal/bigfile/asciifold"
	"novera/internal/bigfile/regexutil"
)

const defaultRegexMatchWindow = 1 * 1024 * 1024
const maxBackwardRegexHits = MaxCollectedHits
const maxRegexChunkSize = MaxChunkBytes

// RegexOptions controls chunked regex search.
type RegexOptions struct {
	ChunkSize int
	MaxHits   int
	// OnExtraMatch lets collection report truncation without retaining an extra preview.
	OnExtraMatch    func()
	StartOffset     int64
	Backward        bool
	CaseInsensitive bool
	WholeWord       bool
	MaxMatchWindow  int
	Progress        func(Progress)
}

// CollectRegexp returns up to opts.MaxHits regex matches with previews.
func CollectRegexp(ctx context.Context, r ReaderAtSize, pattern []byte, opts RegexOptions, previewBytes int) ([]Result, error) {
	interactive := opts.ChunkSize == 0 && opts.MaxMatchWindow == 0 && opts.MaxHits == 1
	if err := validateRegexOptions(opts); err != nil {
		return nil, err
	}
	if err := validateCollectRequest(len(pattern), opts.MaxHits, previewBytes); err != nil {
		return nil, err
	}
	opts = normalizeRegexOptions(opts)
	if err := validateRegexOptions(opts); err != nil {
		return nil, err
	}
	re, analysis, err := regexutil.CompileBounded(pattern, opts.CaseInsensitive, opts.MaxMatchWindow)
	if err != nil {
		return nil, err
	}
	if err := validateCollectRequest(int(analysis.MaxMatchBytes), opts.MaxHits, previewBytes); err != nil {
		return nil, err
	}

	var results []Result
	limit := opts.MaxHits
	if opts.OnExtraMatch != nil {
		opts.MaxHits++
	}
	width := max(1, int(analysis.MaxMatchBytes))
	// Wide repeats can spend the request deadline in a single 4 MiB scan.
	// Checkpoint more often while retaining the entire proven overlap.
	if interactive && width >= 512 {
		opts.ChunkSize = max(firstFindChunk, 2*width)
		opts.MaxMatchWindow = width
	}
	find := findRegexp
	if opts.Backward {
		find = findRegexpBackward
	}
	err = find(ctx, r, re, opts, width, func(m Match) error {
		if len(results) == limit {
			opts.OnExtraMatch()
			return nil
		}
		preview, start, err := previewAt(r, m.Offset, m.Length, previewBytes, "UTF-8")
		if err != nil {
			return err
		}
		results = append(results, Result{
			Match:        m,
			PreviewStart: start,
			Preview:      preview,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// FindRegexp scans a file-like object in chunks and emits regex matches.
func FindRegexp(ctx context.Context, r ReaderAtSize, re *regexp.Regexp, opts RegexOptions, emit func(Match) error) error {
	if re == nil {
		return errors.New("nil regexp")
	}

	if err := validateRegexOptions(opts); err != nil {
		return err
	}
	opts = normalizeRegexOptions(opts)
	width, err := regexutil.CompiledMatchWindow(re, opts.MaxMatchWindow)
	if err != nil {
		return err
	}
	return findRegexp(ctx, r, re, opts, width, emit)
}

func findRegexp(ctx context.Context, r ReaderAtSize, re *regexp.Regexp, opts RegexOptions, width int, emit func(Match) error) error {
	prefix := foldedRegexpPrefix(re)
	findIndex := regexpMatcher(ctx, re, width)
	size := r.Size()
	if size < 0 {
		return errors.New("source size must not be negative")
	}
	startOffset := clampOffset(opts.StartOffset, size)
	nextMatchOffset := startOffset
	hits := 0
	var window []byte // reused across chunks (grow-only), like the plain path

	for off := startOffset; off < size; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		primaryEnd := off + min(int64(opts.ChunkSize), size-off)
		// Boundary assertions are rejected by ValidateCompiledBounded, so no
		// left context is needed. Restarting in a left overlap can choose a
		// different non-overlapping match alignment in repetitive input.
		windowStart := off
		windowEnd := primaryEnd + min(int64(width), size-primaryEnd)
		if opts.WholeWord {
			// Context for the adjacent runes, never for starting matches.
			windowStart = max(0, off-utf8.UTFMax)
			windowEnd += min(int64(utf8.UTFMax), size-windowEnd)
		}
		need := windowEnd - windowStart
		if int64(cap(window)) < need {
			window = make([]byte, need)
		}
		window = window[:need]
		readWindow, windowErr := r.ReadAt(window, windowStart)
		if windowErr != nil && !errors.Is(windowErr, io.EOF) {
			return windowErr
		}
		if readWindow != len(window) {
			return io.ErrUnexpectedEOF
		}
		window = window[:readWindow]
		availableEnd := windowStart + int64(readWindow)
		if availableEnd < primaryEnd {
			primaryEnd = availableEnd
		}
		if primaryEnd <= off {
			break
		}
		// A continuation byte at the start of the next regexp slice would
		// appear as an artificial U+FFFD. Keep the whole source rune together,
		// including when the configured chunk is smaller than that rune.
		edge := int(primaryEnd - windowStart)
		if edge < len(window) && !utf8.RuneStart(window[edge]) {
			start := edge
			for start > 0 && edge-start < utf8.UTFMax-1 && !utf8.RuneStart(window[start]) {
				start--
			}
			if _, n := utf8.DecodeRune(window[start:]); start+n > edge {
				if windowStart+int64(start) <= off {
					start += n
				}
				primaryEnd = windowStart + int64(start)
			}
		}

		// Moving cursor instead of FindAllIndex(window, -1): stop as soon as we hit
		// MaxHits (FindNext uses MaxHits=1) instead of finding every match in the
		// whole window first.
		reachedMaxHits := false
		for pos := int(max(nextMatchOffset, off) - windowStart); pos <= len(window); {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(prefix) > 0 {
				next := asciifold.IndexFolded(window[pos:], prefix)
				if next < 0 || pos+next >= int(primaryEnd-windowStart) {
					break
				}
				pos += next
			}
			loc := findIndex(window[pos:])
			if err := ctx.Err(); err != nil {
				return err
			}
			if loc == nil {
				break
			}
			mStart, mEnd := loc[0]+pos, loc[1]+pos
			absStart := windowStart + int64(mStart)
			if absStart >= primaryEnd {
				break
			}
			if !wordBoundaryOK(window, mStart, mEnd-mStart, windowStart, size, opts.WholeWord) {
				_, runeBytes := utf8.DecodeRune(window[mStart:])
				pos = mStart + max(1, runeBytes)
				continue
			}
			if absStart >= off {
				if err := emit(Match{Offset: absStart, Length: mEnd - mStart}); err != nil {
					return err
				}
				hits++
				nextMatchOffset = windowStart + int64(mEnd)
				if opts.MaxHits > 0 && hits >= opts.MaxHits {
					reachedMaxHits = true
					break
				}
			}
			if loc[1] > loc[0] {
				pos = mEnd
			} else {
				pos = mEnd + 1 // zero-width match: advance to avoid an infinite loop
			}
		}

		off = primaryEnd

		if opts.Progress != nil {
			opts.Progress(Progress{
				BytesProcessed: off,
				BytesTotal:     size,
				Matches:        int64(hits),
			})
		}
		if reachedMaxHits {
			return nil
		}
	}

	return nil
}

// FindRegexpBackward scans from opts.StartOffset toward the beginning and emits
// matches in descending order. A positive MaxHits bounds the retained tail for
// each chunk; an unbounded request fails if one chunk exceeds the fixed safety
// ceiling instead of materializing every match in a dense window.
func FindRegexpBackward(ctx context.Context, r ReaderAtSize, re *regexp.Regexp, opts RegexOptions, emit func(Match) error) error {
	if re == nil {
		return errors.New("nil regexp")
	}

	if err := validateRegexOptions(opts); err != nil {
		return err
	}
	opts = normalizeRegexOptions(opts)
	width, err := regexutil.CompiledMatchWindow(re, opts.MaxMatchWindow)
	if err != nil {
		return err
	}
	return findRegexpBackward(ctx, r, re, opts, width, emit)
}

func findRegexpBackward(ctx context.Context, r ReaderAtSize, re *regexp.Regexp, opts RegexOptions, width int, emit func(Match) error) error {
	prefix := foldedRegexpPrefix(re)
	findIndex := regexpMatcher(ctx, re, width)
	if opts.MaxHits > maxBackwardRegexHits {
		return errors.New("maximum hits exceeds the backward-search safety limit")
	}
	size := r.Size()
	if size < 0 {
		return errors.New("source size must not be negative")
	}
	endOffset := opts.StartOffset
	if endOffset <= 0 || endOffset > size {
		endOffset = size
	}

	hits := 0
	var window []byte // reused across chunks (grow-only)

	var processed int64
	for end := endOffset; end > 0; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		chunkStart := end - int64(opts.ChunkSize)
		if chunkStart < 0 {
			chunkStart = 0
		}
		// Keep the original left overlap: restarting an earlier match at a
		// different byte can change which non-overlapping starts survive.
		windowStart := chunkStart - int64(opts.MaxMatchWindow)
		if windowStart < 0 {
			windowStart = 0
		}
		windowEnd := end + min(int64(width), endOffset-end)
		matchStartOffset, matchEndOffset := windowStart, windowEnd
		if opts.WholeWord {
			windowStart = max(0, windowStart-utf8.UTFMax)
			windowEnd += min(int64(utf8.UTFMax), size-windowEnd)
		}
		need := windowEnd - windowStart
		if int64(cap(window)) < need {
			window = make([]byte, need)
		}
		window = window[:need]
		readWindow, windowErr := r.ReadAt(window, windowStart)
		if windowErr != nil && !errors.Is(windowErr, io.EOF) {
			return windowErr
		}
		if readWindow != len(window) {
			return io.ErrUnexpectedEOF
		}
		window = window[:readWindow]
		remaining := maxBackwardRegexHits
		if opts.MaxHits > 0 {
			remaining = opts.MaxHits - hits
		}
		matches := make([]Match, 0, remaining)
		ringStart := 0
		// The right-hand context belongs only to the word boundary check.
		matchData := window[:matchEndOffset-windowStart]
		for pos := int(matchStartOffset - windowStart); pos <= len(matchData); {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(prefix) > 0 {
				next := asciifold.IndexFolded(matchData[pos:], prefix)
				if next < 0 || pos+next >= int(end-windowStart) {
					break
				}
				pos += next
			}
			loc := findIndex(matchData[pos:])
			if err := ctx.Err(); err != nil {
				return err
			}
			if loc == nil {
				break
			}
			matchStart, matchEnd := pos+loc[0], pos+loc[1]
			absStart := windowStart + int64(matchStart)
			if !wordBoundaryOK(window, matchStart, matchEnd-matchStart, windowStart, size, opts.WholeWord) {
				_, runeBytes := utf8.DecodeRune(window[matchStart:])
				pos = matchStart + max(1, runeBytes)
				continue
			}
			if absStart < chunkStart {
				// The match belongs to the preceding chunk.
			} else if absStart >= end {
				break
			} else if len(matches) < remaining {
				matches = append(matches, Match{Offset: absStart, Length: matchEnd - matchStart})
			} else if opts.MaxHits == 0 {
				return errors.New("backward regex search exceeded the safe per-chunk match limit; specify MaxHits")
			} else {
				matches[ringStart] = Match{Offset: absStart, Length: matchEnd - matchStart}
				ringStart = (ringStart + 1) % len(matches)
			}

			if loc[1] > loc[0] {
				pos = matchEnd
			} else {
				pos = matchEnd + 1
			}
		}

		for i := range slices.Backward(matches) {
			if err := ctx.Err(); err != nil {
				return err
			}
			index := i
			if ringStart != 0 {
				index = (ringStart + i) % len(matches)
			}
			if err := emit(matches[index]); err != nil {
				return err
			}
			hits++
			if opts.MaxHits > 0 && hits >= opts.MaxHits {
				break
			}
		}

		processed += end - chunkStart
		end = chunkStart

		if opts.Progress != nil {
			opts.Progress(Progress{
				BytesProcessed: processed,
				BytesTotal:     endOffset,
				Matches:        int64(hits),
				OverlapBytes:   int64(width),
			})
		}
		if opts.MaxHits > 0 && hits >= opts.MaxHits {
			return nil
		}
	}

	return nil
}

// foldedRegexpPrefix returns a mandatory prefix only while every possible
// spelling is byte-stable ASCII. Stop before Unicode folds like K/K or S/ſ.
// regexpMatcher handles case-sensitive literal prefixes.
func foldedRegexpPrefix(re *regexp.Regexp) []byte {
	if prefix, _ := re.LiteralPrefix(); prefix != "" {
		return nil
	}
	node, err := syntax.Parse(re.String(), syntax.Perl)
	if err != nil {
		return nil
	}
	for node.Op == syntax.OpCapture || node.Op == syntax.OpConcat {
		node = node.Sub[0]
	}
	if node.Op != syntax.OpLiteral || node.Flags&syntax.FoldCase == 0 {
		return nil
	}
	var prefix []byte
	for _, r := range node.Rune {
		fold := unicode.SimpleFold(r)
		if r >= utf8.RuneSelf || fold >= utf8.RuneSelf || unicode.SimpleFold(fold) != r {
			break
		}
		prefix = append(prefix, asciifold.Lower(byte(r)))
		if len(prefix) == 32 {
			break
		}
	}
	if len(prefix) < 2 {
		return nil
	}
	return prefix
}

func compileRegexp(pattern []byte, caseInsensitive bool) (*regexp.Regexp, error) {
	return regexutil.Compile(pattern, caseInsensitive)
}

func normalizeRegexOptions(opts RegexOptions) RegexOptions {
	if opts.ChunkSize == 0 {
		opts.ChunkSize = 4 * 1024 * 1024
	}
	if opts.MaxMatchWindow == 0 {
		opts.MaxMatchWindow = defaultRegexMatchWindow
	}
	if opts.MaxMatchWindow > opts.ChunkSize {
		opts.MaxMatchWindow = opts.ChunkSize
	}
	return opts
}

func validateRegexOptions(opts RegexOptions) error {
	if opts.ChunkSize < 0 {
		return fmt.Errorf("%w: search chunk size must not be negative", regexutil.ErrRegexResourceLimit)
	}
	if opts.ChunkSize > maxRegexChunkSize {
		return fmt.Errorf("%w: search chunk %d exceeds %d bytes", regexutil.ErrRegexResourceLimit, opts.ChunkSize, maxRegexChunkSize)
	}
	if opts.MaxMatchWindow < 0 {
		return fmt.Errorf("%w: regex match window must not be negative", regexutil.ErrRegexResourceLimit)
	}
	if opts.MaxMatchWindow > regexutil.MaxExactMatchWindowBytes {
		return fmt.Errorf("%w: match window %d exceeds %d bytes", regexutil.ErrRegexResourceLimit, opts.MaxMatchWindow, regexutil.MaxExactMatchWindowBytes)
	}
	if opts.MaxHits < 0 {
		return searchLimit("maximum hits must not be negative")
	}
	return nil
}

func clampOffset(offset int64, size int64) int64 {
	if offset < 0 {
		return 0
	}
	if offset > size {
		return size
	}
	return offset
}

// CompileRegexpForTesting exposes regex validation to tests in sibling packages.
func CompileRegexpForTesting(pattern []byte, caseInsensitive bool) (*regexp.Regexp, error) {
	return compileRegexp(pattern, caseInsensitive)
}
