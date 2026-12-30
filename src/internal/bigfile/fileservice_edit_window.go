package bigfile

import (
	"bytes"
	"context"
	"fmt"
	"unicode/utf8"

	"novera/internal/bigfile/manualedit"
)

// GetEditWindow returns a byte-exact, line-aligned UTF-8 window that reflects
// staged edits (reads the edited view when edits exist, else the raw document).
// startByte is aligned down to a line start; pass any byte for go-to / prev.
func (s *FileService) GetEditWindow(fileID string, startByte int64, maxBytes int) (Window, error) {
	if startByte < 0 {
		return Window{}, fmt.Errorf("%w: start byte must not be negative", ErrEditRequestTooLarge)
	}
	if maxBytes < 0 {
		return Window{}, fmt.Errorf("%w: byte budget must not be negative", ErrEditRequestTooLarge)
	}
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return Window{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if err := requireEditableFile(f); err != nil {
		return Window{}, err
	}
	if maxBytes == 0 {
		maxBytes = editWindowBytes
	}
	if maxBytes < utf8.UTFMax {
		return Window{}, fmt.Errorf("%w: requested window %d < %d-byte UTF-8 boundary minimum", ErrEditRequestTooLarge, maxBytes, utf8.UTFMax)
	}
	if maxBytes > maxEditWindowBytes {
		return Window{}, fmt.Errorf("%w: requested window %d > %d bytes", ErrEditRequestTooLarge, maxBytes, maxEditWindowBytes)
	}

	var size int64
	var readRange func(a, b int64) ([]byte, error)
	if f.Edit != nil {
		sess := f.Edit
		size = sess.Size()
		readRange = func(a, b int64) ([]byte, error) {
			return sess.ReadRangeContext(context.Background(), a, b, int64(max(maxBytes, 2*utf8.UTFMax-1)))
		}
	} else {
		size = f.Doc.Size()
		readRange = func(a, b int64) ([]byte, error) { return f.Doc.ReadRange(a, b) }
	}

	if startByte > size {
		startByte = size
	}

	aligned, err := alignToLineStart(readRange, startByte, int64(maxBytes))
	if err != nil {
		return Window{}, err
	}
	aligned, err = alignUTF8WindowStart(readRange, aligned, size)
	if err != nil {
		return Window{}, err
	}
	readEnd := boundedEditWindowEnd(aligned, size, int64(maxBytes))
	raw, err := readRange(aligned, readEnd)
	if err != nil {
		return Window{}, err
	}
	end := aligned + int64(len(raw))
	if readEnd < size {
		if nl := bytes.LastIndexByte(raw, '\n'); nl >= 0 {
			raw = raw[:nl+1]
			end = aligned + int64(nl+1)
		}
	}
	raw, trimmed, err := trimEditableUTF8Suffix(raw, end >= size, "requested window")
	if err != nil {
		return Window{}, err
	}
	end -= int64(trimmed)

	firstLine, lok := f.Doc.ApproxOffsetToLine(aligned)
	approx := true
	switch {
	case aligned == 0:
		firstLine, approx = 1, false
	case !lok || firstLine <= 0:
		firstLine = 1
	}

	offsets := make([]int64, 0, 256)
	numbers := make([]int64, 0, 256)
	lineNo := firstLine
	offsets = append(offsets, aligned)
	numbers = append(numbers, lineNo)
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' {
			lineNo++
			offsets = append(offsets, aligned+int64(i+1))
			numbers = append(numbers, lineNo)
		}
	}

	return Window{
		Revision:    f.Edit.RevisionToken(),
		FileID:      f.ID,
		StartByte:   aligned,
		NextByte:    end,
		Text:        string(raw),
		LineOffsets: offsets,
		LineNumbers: numbers,
		AtBOF:       aligned == 0,
		AtEOF:       end >= size,
		Approx:      approx,
	}, nil
}

// DiffWindow holds corresponding original and edited spans. StartByte and
// NextByte remain edited-coordinate aliases for bridge compatibility.
type DiffWindow struct {
	StartByte         int64  `json:"startByte"`
	NextByte          int64  `json:"nextByte"`
	EditedStartByte   int64  `json:"editedStartByte"`
	EditedNextByte    int64  `json:"editedNextByte"`
	OriginalStartByte int64  `json:"originalStartByte"`
	OriginalNextByte  int64  `json:"originalNextByte"`
	Original          string `json:"original"`
	Edited            string `json:"edited"`
	AtBOF             bool   `json:"atBof"`
	AtEOF             bool   `json:"atEof"`
}

// GetDiffWindow returns the edited and original text for a line-aligned window,
// for the side-by-side diff view.
func (s *FileService) GetDiffWindow(fileID string, startByte int64, maxBytes int) (DiffWindow, error) {
	if startByte < 0 {
		return DiffWindow{}, fmt.Errorf("%w: start byte must not be negative", ErrEditRequestTooLarge)
	}
	if maxBytes < 0 {
		return DiffWindow{}, fmt.Errorf("%w: byte budget must not be negative", ErrEditRequestTooLarge)
	}
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return DiffWindow{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if err := requireEditableFile(f); err != nil {
		return DiffWindow{}, err
	}
	if maxBytes == 0 {
		maxBytes = editWindowBytes
	}
	if maxBytes < utf8.UTFMax {
		return DiffWindow{}, fmt.Errorf("%w: requested diff window %d < %d-byte UTF-8 boundary minimum", ErrEditRequestTooLarge, maxBytes, utf8.UTFMax)
	}
	if maxBytes > maxEditWindowBytes {
		return DiffWindow{}, fmt.Errorf("%w: requested diff window %d > %d bytes", ErrEditRequestTooLarge, maxBytes, maxEditWindowBytes)
	}
	var size int64
	var editedRange func(a, b int64) ([]byte, error)
	if f.Edit != nil && f.Edit.HasEdits() {
		sess := f.Edit
		size = sess.Size()
		editedRange = func(a, b int64) ([]byte, error) {
			return sess.ReadRangeContext(context.Background(), a, b, int64(max(maxBytes, 2*utf8.UTFMax-1)))
		}
	} else {
		size = f.Doc.Size()
		editedRange = func(a, b int64) ([]byte, error) { return f.Doc.ReadRange(a, b) }
	}
	if startByte > size {
		startByte = size
	}
	aligned, err := alignToLineStart(editedRange, startByte, int64(maxBytes))
	if err != nil {
		return DiffWindow{}, err
	}
	// A prior page shortened by a deletion may have ended inside a line.
	// Do not rewind to that line if the paired source span cannot reach
	// the next complete character within this page's independent budget.
	if aligned < startByte && f.Edit.HasEdits() {
		probe := boundedEditWindowEnd(startByte, size, utf8.UTFMax)
		span, ok := f.Edit.DiffSourceSpan(aligned, probe)
		if !ok {
			return DiffWindow{}, ErrDiffCoordinateMapping
		}
		if span.End-span.Start > int64(maxBytes) {
			aligned = startByte
		}
	}
	aligned, err = alignUTF8WindowStart(editedRange, aligned, size)
	if err != nil {
		return DiffWindow{}, err
	}
	end := boundedEditWindowEnd(aligned, size, int64(maxBytes))
	ed, err := editedRange(aligned, end)
	if err != nil {
		return DiffWindow{}, err
	}
	if end < size {
		if nl := bytes.LastIndexByte(ed, '\n'); nl >= 0 {
			ed = ed[:nl+1]
			end = aligned + int64(nl+1)
		}
	}
	ed, trimmed, err := trimEditableUTF8Suffix(ed, end >= size, "diff window")
	if err != nil {
		return DiffWindow{}, err
	}
	end -= int64(trimmed)
	docSize := f.Doc.Size()
	oStart, oEnd := aligned, end
	if f.Edit != nil && f.Edit.HasEdits() {
		mapped, prefix, err := fitDiffSpan(f.Edit, aligned, ed, maxBytes)
		if err != nil {
			return DiffWindow{}, err
		}
		ed = ed[:prefix]
		end = aligned + int64(prefix)
		oStart, oEnd = mapped.Start, mapped.End
	}
	if oStart < 0 || oEnd < oStart || oEnd > docSize {
		return DiffWindow{}, fmt.Errorf(
			"%w: edited range [%d,%d) mapped outside source size %d as [%d,%d)",
			ErrDiffCoordinateMapping, aligned, end, docSize, oStart, oEnd,
		)
	}
	if oEnd-oStart > int64(maxBytes) {
		return DiffWindow{}, fmt.Errorf("%w: mapped original diff span %d > %d bytes", ErrEditRequestTooLarge, oEnd-oStart, maxBytes)
	}
	var orig []byte
	if oEnd > oStart {
		if f.Edit != nil && f.Edit.HasEdits() {
			orig, err = f.Edit.ReadSourceRangeContext(context.Background(), oStart, oEnd, int64(maxBytes))
		} else {
			orig, err = f.Doc.ReadRange(oStart, oEnd)
		}
		if err != nil {
			return DiffWindow{}, err
		}
		if err := validateEditableWindowBytes(orig, "original diff window"); err != nil {
			return DiffWindow{}, err
		}
	}
	return DiffWindow{
		StartByte:         aligned,
		NextByte:          end,
		EditedStartByte:   aligned,
		EditedNextByte:    end,
		OriginalStartByte: oStart,
		OriginalNextByte:  oEnd,
		Original:          string(orig),
		Edited:            string(ed),
		AtBOF:             aligned == 0,
		AtEOF:             end >= size,
	}, nil
}

// fitDiffSpan shortens the edited side when deleted bytes would otherwise
// push the corresponding original span over budget. The source end is
// monotonic, so even a dense deletion history needs only logarithmic probes.
func fitDiffSpan(edit *manualedit.Session, start int64, text []byte, budget int) (manualedit.Range, int, error) {
	mapPrefix := func(n int) (manualedit.Range, bool) {
		return edit.DiffSourceSpan(start, start+int64(n))
	}
	span, ok := mapPrefix(len(text))
	if !ok {
		return manualedit.Range{}, 0, ErrDiffCoordinateMapping
	}
	if span.End-span.Start <= int64(budget) {
		return span, len(text), nil
	}
	lo, hi := 0, len(text)
	for lo+1 < hi {
		mid := (lo + hi) / 2
		part, ok := mapPrefix(mid)
		if !ok {
			return manualedit.Range{}, 0, ErrDiffCoordinateMapping
		}
		if part.End-part.Start <= int64(budget) {
			lo = mid
		} else {
			hi = mid
		}
	}
	for lo > 0 && !utf8.RuneStart(text[lo]) {
		lo--
	}
	if lo == 0 {
		return manualedit.Range{}, 0, fmt.Errorf("%w: deleted source bytes exceed the diff window", ErrEditRequestTooLarge)
	}
	span, ok = mapPrefix(lo)
	if !ok {
		return manualedit.Range{}, 0, ErrDiffCoordinateMapping
	}
	return span, lo, nil
}

// boundedEditWindowEnd returns min(start+budget, size) without evaluating an
// overflowing addition. Callers validate budget and clamp start into [0,size].
func boundedEditWindowEnd(start, size, budget int64) int64 {
	if budget <= 0 || start >= size {
		return start
	}
	if budget >= size-start {
		return size
	}
	return start + budget
}

func validateEditableWindowBytes(raw []byte, label string) error {
	if bytes.IndexByte(raw, '\r') >= 0 {
		return fmt.Errorf("%w: %s contains CR or CRLF line endings", ErrFileNotEditable, label)
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return fmt.Errorf("%w: %s contains NUL bytes", ErrFileNotEditable, label)
	}
	if !utf8.Valid(raw) {
		return fmt.Errorf("%w: %s is not valid UTF-8 text", ErrFileNotEditable, label)
	}
	return nil
}

func alignUTF8WindowStart(readRange func(a, b int64) ([]byte, error), start, size int64) (int64, error) {
	if start <= 0 || start >= size {
		return start, nil
	}
	probeStart := start - (utf8.UTFMax - 1)
	if probeStart < 0 {
		probeStart = 0
	}
	probeEnd := boundedEditWindowEnd(start, size, utf8.UTFMax)
	probe, err := readRange(probeStart, probeEnd)
	if err != nil {
		return 0, err
	}
	relative := int(start - probeStart)
	if relative >= len(probe) || probe[relative]&0xc0 != 0x80 {
		return start, nil
	}
	for candidate := relative - 1; candidate >= 0 && relative-candidate < utf8.UTFMax; candidate-- {
		if probe[candidate]&0xc0 == 0x80 {
			continue
		}
		_, width := utf8.DecodeRune(probe[candidate:])
		if width > 1 && candidate+width > relative && candidate+width <= len(probe) && utf8.Valid(probe[candidate:candidate+width]) {
			return probeStart + int64(candidate+width), nil
		}
		break
	}
	return 0, fmt.Errorf("%w: byte offset %d begins at an isolated UTF-8 continuation byte", ErrFileNotEditable, start)
}

func trimEditableUTF8Suffix(raw []byte, atEOF bool, label string) ([]byte, int, error) {
	if bytes.IndexByte(raw, '\r') >= 0 {
		return nil, 0, fmt.Errorf("%w: %s contains CR or CRLF line endings", ErrFileNotEditable, label)
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return nil, 0, fmt.Errorf("%w: %s contains NUL bytes", ErrFileNotEditable, label)
	}
	if utf8.Valid(raw) {
		return raw, 0, nil
	}
	if !atEOF {
		for trim := 1; trim < utf8.UTFMax && trim <= len(raw); trim++ {
			prefix := raw[:len(raw)-trim]
			suffix := raw[len(raw)-trim:]
			if utf8.Valid(prefix) && !utf8.FullRune(suffix) {
				return prefix, trim, nil
			}
		}
	}
	return nil, 0, fmt.Errorf("%w: %s is not valid UTF-8 text", ErrFileNotEditable, label)
}

// alignToLineStart returns the offset of the line start at or before start,
// scanning back at most maxScan bytes.
func alignToLineStart(readRange func(a, b int64) ([]byte, error), start int64, maxScan int64) (int64, error) {
	if start <= 0 {
		return 0, nil
	}
	// Leave room for the entire next rune. Otherwise a previous window
	// ending just before a partial rune could align back to itself forever.
	from := start - max(0, maxScan-(utf8.UTFMax-1))
	if from < 0 {
		from = 0
	}
	buf, err := readRange(from, start)
	if err != nil {
		return 0, err
	}
	if nl := bytes.LastIndexByte(buf, '\n'); nl >= 0 {
		return from + int64(nl) + 1, nil
	}
	// No line boundary exists within the bounded backward scan. Starting at the
	// requested offset keeps the window bounded and guarantees forward progress;
	// callers treat it as a long-line fragment rather than an exact line start.
	return start, nil
}
