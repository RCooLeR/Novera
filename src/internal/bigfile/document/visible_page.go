package document

import (
	"errors"
	"fmt"
	"math"

	"novera/internal/bigfile/newlines"
)

var ErrVisiblePageLimit = errors.New("visible page request exceeds the bounded viewport limits")

const (
	maxVisiblePageLines   = 10_000
	maxVisiblePageBytes   = 16 * 1024 * 1024
	maxVisibleLineBytes   = 1 * 1024 * 1024
	maxLongLineProbeBytes = 16 * 1024 * 1024
)

// VisibleLinesFromOffset returns displayable logical line slices from a byte offset.
// It reads a bounded byte window and truncates individual lines that exceed the
// configured visual line budget.
func (d *FileDocument) VisibleLinesFromOffset(offset int64, count int, opts VisibleLineOptions) ([]VisualLine, error) {
	page, err := d.VisiblePageFromOffset(offset, count, opts)
	if err != nil {
		return nil, err
	}
	return page.Lines, nil
}

// VisiblePageFromOffset returns a bounded page of visual lines and the next byte offset.
func (d *FileDocument) VisiblePageFromOffset(offset int64, count int, opts VisibleLineOptions) (VisiblePage, error) {
	page := VisiblePage{StartOffset: d.ClampOffset(offset), NextOffset: d.ClampOffset(offset)}
	if count <= 0 {
		return page, nil
	}
	if count > maxVisiblePageLines {
		return page, fmt.Errorf("%w: line count %d > %d", ErrVisiblePageLimit, count, maxVisiblePageLines)
	}
	if opts.MaxBytes > maxVisiblePageBytes {
		return page, fmt.Errorf("%w: page bytes %d > %d", ErrVisiblePageLimit, opts.MaxBytes, maxVisiblePageBytes)
	}
	if opts.MaxLineBytes > maxVisibleLineBytes {
		return page, fmt.Errorf("%w: line bytes %d > %d", ErrVisiblePageLimit, opts.MaxLineBytes, maxVisibleLineBytes)
	}
	if opts.LongLineLimitBytes > maxLongLineProbeBytes {
		return page, fmt.Errorf("%w: long-line probe %d > %d", ErrVisiblePageLimit, opts.LongLineLimitBytes, maxLongLineProbeBytes)
	}
	if opts.HorizontalByteOffset < 0 {
		return page, fmt.Errorf("%w: horizontal byte offset must be non-negative", ErrVisiblePageLimit)
	}
	offset = page.StartOffset
	if offset >= d.size {
		return page, nil
	}
	if opts.MaxLineBytes <= 0 {
		opts.MaxLineBytes = 4096
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 64 * 1024
	}
	if opts.MaxBytes < opts.MaxLineBytes {
		opts.MaxBytes = opts.MaxLineBytes
	}
	if opts.FirstLineNumber <= 0 {
		opts.FirstLineNumber = 1
	}
	if opts.FirstLineNumber > math.MaxInt64-int64(count) {
		return page, fmt.Errorf("%w: first line number overflows requested page", ErrVisiblePageLimit)
	}

	end := d.size
	if int64(opts.MaxBytes) <= d.size-offset {
		end = offset + int64(opts.MaxBytes)
	}
	data, err := d.ReadRange(offset, end)
	if err != nil {
		return page, err
	}
	startsInsideLine, err := d.offsetStartsInsideLine(offset)
	if err != nil {
		return page, err
	}

	lines := make([]VisualLine, 0, count)
	lineNumber := opts.FirstLineNumber
	pos := 0

	for len(lines) < count && pos < len(data) {
		lineStart := pos
		lineEnd := len(data)
		hasNewline := false
		newlineWidth := 0
		br, hasBreak, breakErr := d.firstLineBreakWithLookahead(data[lineStart:], offset+int64(lineStart), offset+int64(len(data)))
		if breakErr != nil {
			return page, breakErr
		}
		if hasBreak {
			lineEnd = int(br.Start - offset)
			hasNewline = true
			newlineWidth = int(br.End - br.Start)
		}

		contentEnd := lineEnd
		contentEnd = trimLineEndingPrefix(data, lineStart, contentEnd, d.meta.Encoding)

		displayStart := lineStart
		if opts.HorizontalByteOffset < contentEnd-lineStart {
			displayStart += opts.HorizontalByteOffset
		} else if opts.HorizontalByteOffset > 0 {
			displayStart = contentEnd
		}
		displayStart = alignVisibleDisplayStart(data, lineStart, displayStart, contentEnd, offset, d.meta.Encoding)
		if opts.HorizontalByteOffset > 0 {
			hasLeftHidden := contentEnd > lineStart || (lineStart == 0 && startsInsideLine)
			hasRightHidden := false
			truncated := false
			if displayStart > contentEnd {
				displayStart = contentEnd
				truncated = true
			}

			displayEnd := contentEnd
			if displayEnd-displayStart > opts.MaxLineBytes {
				displayEnd = displayStart + opts.MaxLineBytes
				displayEnd = alignVisibleDisplayEnd(data, displayStart, displayEnd, offset, d.meta.Encoding)
				truncated = true
				hasRightHidden = true
			}
			if !hasNewline && offset+int64(len(data)) < d.size {
				truncated = true
				hasRightHidden = true
			}
			if displayStart == contentEnd && !hasNewline && offset+int64(len(data)) < d.size {
				hasRightHidden = true
			}

			exceedsRenderLimit := false
			if opts.LongLineLimitBytes > 0 && (truncated || hasLeftHidden || hasRightHidden) {
				exceedsRenderLimit, err = d.lineExceedsByteLimit(offset+int64(lineStart), opts.LongLineLimitBytes)
				if err != nil {
					return page, err
				}
			}

			displayText, displayByteOffsets := decodeVisibleTextWithOffsets(d.meta.Encoding, data[displayStart:displayEnd], offset+int64(displayStart) == 0)
			lines = append(lines, VisualLine{
				LineNumber:             lineNumber,
				Offset:                 offset + int64(displayStart),
				DisplayOffset:          offset + int64(displayStart),
				DisplayEndOffset:       offset + int64(displayEnd),
				DisplayRuneByteOffsets: displayByteOffsets,
				Text:                   displayText,
				Truncated:              truncated,
				HorizontalByteOffset:   opts.HorizontalByteOffset,
				HasLeftHidden:          hasLeftHidden,
				HasRightHidden:         hasRightHidden,
				ExceedsRenderLimit:     exceedsRenderLimit,
				RenderLimitBytes:       opts.LongLineLimitBytes,
			})

			if !hasNewline {
				pos = len(data)
				break
			}
			pos = lineEnd + newlineWidth
			lineNumber++
			continue
		}

		lineContinuesBeyondRead := !hasNewline && offset+int64(len(data)) < d.size
		lineExceedsVisibleWidth := contentEnd-lineStart > opts.MaxLineBytes || lineContinuesBeyondRead
		exceedsRenderLimit := false
		if opts.LongLineLimitBytes > 0 && lineExceedsVisibleWidth {
			exceedsRenderLimit, err = d.lineExceedsByteLimit(offset+int64(lineStart), opts.LongLineLimitBytes)
			if err != nil {
				return page, err
			}
		}

		stopPage := false
		for {
			displayEnd := contentEnd
			if displayEnd-displayStart > opts.MaxLineBytes {
				displayEnd = displayStart + opts.MaxLineBytes
				displayEnd = alignVisibleDisplayEnd(data, displayStart, displayEnd, offset, d.meta.Encoding)
				if displayEnd == displayStart {
					return page, fmt.Errorf("%w: line byte budget %d cannot hold one complete character", ErrVisiblePageLimit, opts.MaxLineBytes)
				}
			}
			hasRightHidden := displayEnd < contentEnd || lineContinuesBeyondRead
			hasLeftHidden := displayStart > lineStart || (displayStart == lineStart && lineStart == 0 && startsInsideLine)
			displayText, displayByteOffsets := decodeVisibleTextWithOffsets(d.meta.Encoding, data[displayStart:displayEnd], offset+int64(displayStart) == 0)
			lines = append(lines, VisualLine{
				LineNumber:             lineNumber,
				Offset:                 offset + int64(displayStart),
				DisplayOffset:          offset + int64(displayStart),
				DisplayEndOffset:       offset + int64(displayEnd),
				DisplayRuneByteOffsets: displayByteOffsets,
				Text:                   displayText,
				Truncated:              hasRightHidden,
				HorizontalByteOffset:   opts.HorizontalByteOffset,
				HasLeftHidden:          hasLeftHidden,
				HasRightHidden:         hasRightHidden,
				ExceedsRenderLimit:     exceedsRenderLimit,
				RenderLimitBytes:       opts.LongLineLimitBytes,
			})

			if len(lines) >= count {
				if displayEnd >= contentEnd && hasNewline {
					pos = lineEnd + newlineWidth
				} else {
					pos = displayEnd
				}
				stopPage = true
				break
			}
			if displayEnd >= contentEnd {
				break
			}
			displayStart = displayEnd
		}
		if stopPage {
			break
		}
		if !hasNewline {
			pos = len(data)
			break
		}
		pos = lineEnd + newlineWidth
		lineNumber++
	}

	page.Lines = lines
	page.NextOffset = d.ClampOffset(offset + int64(pos))
	if page.NextOffset == page.StartOffset && page.NextOffset < d.size {
		page.NextOffset = d.ClampOffset(page.StartOffset + int64(len(data)))
	}

	return page, nil
}

// firstLineBreakWithLookahead resolves a CR or UTF-16 code unit that begins in
// the bounded data and completes immediately after it. The fixed four-byte
// lookahead affects framing only and is never appended to the visible payload.
func (d *FileDocument) firstLineBreakWithLookahead(data []byte, absoluteStart int64, dataEnd int64) (newlines.Break, bool, error) {
	scanner := newlines.New(d.meta.Encoding)
	var found newlines.Break
	ok := false
	emit := func(br newlines.Break) bool {
		found = br
		ok = true
		return false
	}
	completed := scanner.Scan(data, absoluteStart, emit)
	if !completed || ok {
		return found, ok, nil
	}
	if dataEnd >= d.size {
		scanner.Finish(emit)
		return found, ok, nil
	}
	lookaheadEnd := dataEnd + 4
	if lookaheadEnd < dataEnd || lookaheadEnd > d.size {
		lookaheadEnd = d.size
	}
	lookahead, err := d.ReadRangeWithLimit(dataEnd, lookaheadEnd, 4)
	if err != nil {
		return newlines.Break{}, false, err
	}
	scanner.Scan(lookahead, dataEnd, func(br newlines.Break) bool {
		if br.Start < dataEnd {
			return emit(br)
		}
		return false
	})
	return found, ok, nil
}

func (d *FileDocument) lineExceedsByteLimit(offset int64, limit int) (bool, error) {
	if d == nil || limit <= 0 {
		return false, nil
	}
	offset = d.ClampOffset(offset)

	lineStart, exceedsLeft, err := d.findLineStartWithinLimit(offset, int64(limit))
	if err != nil {
		return false, err
	}
	if exceedsLeft {
		return true, nil
	}

	remaining := int64(limit) - abs64(offset-lineStart)
	lineEnd, exceedsRight, err := d.findLineEndWithinLimit(offset, remaining)
	if err != nil {
		return false, err
	}
	if exceedsRight {
		return true, nil
	}

	return lineEnd-lineStart > int64(limit), nil
}

func (d *FileDocument) offsetStartsInsideLine(offset int64) (bool, error) {
	if d == nil || offset <= 0 {
		return false, nil
	}
	offset = d.ClampOffset(offset)
	if offset <= 0 {
		return false, nil
	}

	start := offset - 4
	if start < 0 {
		start = 0
	}
	if (d.meta.Encoding == "UTF-16LE" || d.meta.Encoding == "UTF-16BE") && start&1 != 0 {
		start--
	}
	end := offset + 4
	if end < offset || end > d.size {
		end = d.size
	}
	data, err := d.ReadRangeWithLimit(start, end, 8)
	if err != nil {
		return false, err
	}
	scanner := newlines.New(d.meta.Encoding)
	isStart := false
	emit := func(br newlines.Break) bool {
		if br.End == offset {
			isStart = true
			return false
		}
		return true
	}
	completed := scanner.Scan(data, start, emit)
	if completed && end == d.size {
		scanner.Finish(emit)
	}
	return !isStart, nil
}

func (d *FileDocument) findLineStartWithinLimit(offset int64, limit int64) (int64, bool, error) {
	if offset <= 0 {
		return 0, false, nil
	}

	if limit < 0 {
		return offset, true, nil
	}
	start := int64(0)
	if limit < offset {
		start = offset - limit
	}
	if start > 4 {
		start -= 4
	} else {
		start = 0
	}
	if (d.meta.Encoding == "UTF-16LE" || d.meta.Encoding == "UTF-16BE") && start&1 != 0 {
		start--
	}
	end := offset + 4
	if end < offset || end > d.size {
		end = d.size
	}
	data, err := d.ReadRangeWithLimit(start, end, end-start)
	if err != nil {
		return 0, false, err
	}
	scanner := newlines.New(d.meta.Encoding)
	var last newlines.Break
	found := false
	emit := func(br newlines.Break) bool {
		if br.End <= offset {
			last = br
			found = true
		}
		return true
	}
	scanner.Scan(data, start, emit)
	if end == d.size {
		scanner.Finish(emit)
	}
	if found {
		if offset-last.End > limit {
			return last.End, true, nil
		}
		return last.End, false, nil
	}
	if start > 0 {
		return start, true, nil
	}
	return 0, false, nil
}

func (d *FileDocument) findLineEndWithinLimit(offset int64, limit int64) (int64, bool, error) {
	if offset >= d.size {
		return d.size, false, nil
	}
	if limit < 0 {
		return offset, true, nil
	}

	end := offset + limit
	if end < offset || end > d.size {
		end = d.size
	}
	if end < d.size {
		probeEnd := end + 4
		if probeEnd < end || probeEnd > d.size {
			probeEnd = d.size
		}
		end = probeEnd
	}
	data, err := d.ReadRangeWithLimit(offset, end, end-offset)
	if err != nil {
		return 0, false, err
	}
	scanner := newlines.New(d.meta.Encoding)
	var first newlines.Break
	found := false
	emit := func(br newlines.Break) bool {
		first = br
		found = true
		return false
	}
	completed := scanner.Scan(data, offset, emit)
	if completed && end == d.size {
		scanner.Finish(emit)
	}
	if found {
		if first.Start-offset > limit {
			return first.Start, true, nil
		}
		return first.Start, false, nil
	}
	if end < d.size {
		return end, true, nil
	}
	return d.size, false, nil
}
