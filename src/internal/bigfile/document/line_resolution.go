package document

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"novera/internal/bigfile/lineindex"
	"novera/internal/bigfile/newlines"
)

const exactScanChunkSize = 1024 * 1024

var exactScanBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, exactScanChunkSize)
		return &buf
	},
}

type exactOffsetLineMemo struct {
	Valid  bool
	Offset int64
	Line   int64
}

type exactLineStartMemo struct {
	Valid  bool
	Line   int64
	Offset int64
}

// Retain one in-progress go-to request per document. The scanner carries an
// incomplete UTF-16 unit or pending CR across the bounded request boundary.
type lineScanContinuation struct {
	target   int64
	next     int64
	position LineStartLookupResult
	scanner  newlines.Scanner
}

func (d *FileDocument) ApproxOffsetToLine(offset int64) (line int64, ok bool) {
	entry, ok := d.idx.ApproxOffsetToLine(offset)
	if !ok {
		return 0, false
	}
	return entry.Line, true
}

// ExactOffsetToLine returns the exact line containing offset after indexing completes.
func (d *FileDocument) ExactOffsetToLine(offset int64) (line int64, ok bool, err error) {
	return d.exactOffsetToLine(offset, -1)
}

func (d *FileDocument) exactOffsetToLine(offset, maxScanBytes int64) (line int64, ok bool, err error) {
	if !d.idx.Done() {
		return 0, false, nil
	}
	offset = d.ClampOffset(offset)
	entry, ok := d.idx.FloorOffsetEntry(offset)
	if !ok {
		return 0, false, nil
	}
	if offset <= entry.Offset {
		return entry.Line, true, nil
	}
	startLine := entry.Line
	startOffset := entry.Offset
	if memo, ok := d.exactOffsetMemoFor(offset, entry); ok {
		startLine = memo.Line
		startOffset = memo.Offset
	}
	if startOffset == offset {
		return startLine, true, nil
	}
	// Budget and scan the same captured anchor. Re-reading the shared memo
	// after checking the budget could select a much earlier starting byte.
	if maxScanBytes >= 0 {
		scanBytes := offset - startOffset
		lookahead := min(int64(4), d.size-offset)
		if scanBytes > maxScanBytes || lookahead > maxScanBytes-scanBytes {
			return 0, false, nil
		}
	}

	bufPtr := takeExactScanBuffer()
	defer releaseExactScanBuffer(bufPtr)
	buf := *bufPtr
	scanner := newlines.New(d.meta.Encoding)
	currentLine := startLine
	readOffset := startOffset
	emitThroughOffset := func(br newlines.Break) bool {
		if br.End <= offset {
			currentLine++
		}
		return true
	}

	for readOffset < offset {
		want := len(buf)
		if remaining := offset - readOffset; remaining < int64(want) {
			want = int(remaining)
		}
		n, readErr := d.ReadAt(buf[:want], readOffset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return 0, false, readErr
		}
		if n != want {
			return 0, false, io.ErrUnexpectedEOF
		}
		scanner.Scan(buf[:n], readOffset, emitThroughOffset)
		readOffset += int64(n)
		if errors.Is(readErr, io.EOF) || n == 0 {
			break
		}
	}
	if readOffset >= d.size {
		scanner.Finish(emitThroughOffset)
	} else if readOffset == offset {
		lookaheadEnd := offset + 4
		if lookaheadEnd < offset || lookaheadEnd > d.size {
			lookaheadEnd = d.size
		}
		if lookaheadEnd > offset {
			lookahead := make([]byte, lookaheadEnd-offset)
			n, readErr := d.ReadAt(lookahead, offset)
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return 0, false, readErr
			}
			if n != len(lookahead) {
				return 0, false, io.ErrUnexpectedEOF
			}
			scanner.Scan(lookahead, offset, emitThroughOffset)
		}
	}

	d.rememberExactOffsetLine(offset, currentLine)
	return currentLine, true, nil
}

// ExactOffsetToLineWithin returns the exact line only when the complete scan
// from the nearest known exact position, including newline lookahead, fits
// within maxScanBytes. A false ok result performs no source scan.
func (d *FileDocument) ExactOffsetToLineWithin(offset int64, maxScanBytes int64) (line int64, ok bool, err error) {
	if maxScanBytes < 0 {
		return 0, false, errors.New("exact offset scan byte budget must not be negative")
	}
	return d.exactOffsetToLine(offset, maxScanBytes)
}

func (d *FileDocument) ApproxLineToOffset(line int64) (offset int64, ok bool) {
	entry, ok := d.idx.ApproxLineToOffset(line)
	if !ok {
		return 0, false
	}
	return entry.Offset, true
}

// LineStartLookupStatus describes why a line-to-offset lookup did or did not
// produce the requested exact line start.
type LineStartLookupStatus uint8

const (
	// LineStartLookupPending means the sparse index was not complete. Result may
	// still contain the nearest currently known index position.
	LineStartLookupPending LineStartLookupStatus = iota
	// LineStartLookupExact means Result.Line and Result.Offset are the requested
	// exact line start.
	LineStartLookupExact
	// LineStartLookupAbsent means a completed index proves the requested line is
	// beyond the final logical line.
	LineStartLookupAbsent
	// LineStartLookupLimited means the requested line may exist, but the exact
	// scan stopped at its byte budget or cancellation boundary. Result may contain
	// the nearest line start that was proven while scanning from the sparse index.
	LineStartLookupLimited
)

// LineStartLookupResult preserves a usable offset zero by separating position
// availability from Offset. For an exact result, Line is the requested line.
// For a pending or limited result, Line is the actual known line at Offset.
type LineStartLookupResult struct {
	Status      LineStartLookupStatus
	Line        int64
	Offset      int64
	HasPosition bool
}

// ExactLineToOffset returns a line start offset after the full sparse index is
// ready. It is the compatibility API for callers that explicitly permit an
// unlimited exact scan; latency-sensitive RPCs must use LookupLineStart.
func (d *FileDocument) ExactLineToOffset(line int64) (offset int64, ok bool, err error) {
	if line <= 0 || !d.idx.Done() {
		return 0, false, nil
	}
	result, err := d.lookupLineStart(context.Background(), line, -1, d.ReadAt)
	if err != nil {
		return 0, false, err
	}
	if result.Status != LineStartLookupExact {
		return 0, false, nil
	}
	return result.Offset, true, nil
}

// LookupLineStart resolves a positive 1-based line under a hard source-read
// budget. It distinguishes an exact result, a line proven absent by a complete
// index, an incomplete index, and a budget/cancellation fallback. A canceled
// scan returns its honest fallback result together with ctx.Err().
func (d *FileDocument) LookupLineStart(ctx context.Context, line int64, maxScanBytes int64) (LineStartLookupResult, error) {
	if maxScanBytes < 0 {
		return LineStartLookupResult{}, errors.New("exact line scan byte budget must not be negative")
	}
	return d.lookupLineStart(ctx, line, maxScanBytes, d.ReadAtValidated)
}

// lookupLineStart uses maxScanBytes < 0 only for ExactLineToOffset's
// compatibility path. readAt is injected so focused tests can prove the hard
// byte ceiling and cancellation behavior without production hooks.
func (d *FileDocument) lookupLineStart(ctx context.Context, line int64, maxScanBytes int64, readAt func([]byte, int64) (int, error)) (LineStartLookupResult, error) {
	if line <= 0 {
		return LineStartLookupResult{}, errors.New("line number must be positive")
	}
	if maxScanBytes < -1 {
		return LineStartLookupResult{}, errors.New("exact line scan byte budget must not be less than -1")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if line == 1 {
		return LineStartLookupResult{Status: LineStartLookupExact, Line: 1, Offset: 0, HasPosition: true}, nil
	}

	progress := d.idx.Progress()
	entry, hasEntry := d.idx.ApproxLineToOffset(line)
	pending := LineStartLookupResult{Status: LineStartLookupPending}
	if hasEntry {
		pending.Line = entry.Line
		pending.Offset = entry.Offset
		pending.HasPosition = true
	}
	if !progress.Done {
		return pending, nil
	}

	// Progress.Lines is the completed count of logical newline breaks. Therefore
	// the last valid 1-based line is Lines+1, including an empty line at EOF after
	// a trailing newline. This proves a missing request without source I/O.
	if line-1 > progress.Lines {
		return LineStartLookupResult{Status: LineStartLookupAbsent}, nil
	}
	if !hasEntry {
		return LineStartLookupResult{}, errors.New("completed line index has no line-start anchor")
	}
	if entry.Line == line {
		d.rememberExactLineStart(line, entry.Offset)
		return LineStartLookupResult{Status: LineStartLookupExact, Line: line, Offset: entry.Offset, HasPosition: true}, nil
	}

	startLine := entry.Line
	startOffset := entry.Offset
	if memo, ok := d.exactLineStartMemoFor(line, entry); ok {
		startLine = memo.Line
		startOffset = memo.Offset
	}
	if startLine == line {
		return LineStartLookupResult{Status: LineStartLookupExact, Line: line, Offset: startOffset, HasPosition: true}, nil
	}
	if startOffset < 0 || startOffset > d.size {
		return LineStartLookupResult{}, errors.New("completed line index has an out-of-range line-start anchor")
	}

	fallback := LineStartLookupResult{
		Status:      LineStartLookupLimited,
		Line:        startLine,
		Offset:      startOffset,
		HasPosition: true,
	}
	if err := ctx.Err(); err != nil {
		return fallback, err
	}
	if maxScanBytes == 0 {
		return fallback, nil
	}

	bufPtr := takeExactScanBuffer()
	defer releaseExactScanBuffer(bufPtr)
	buf := *bufPtr
	scanner := newlines.New(d.meta.Encoding)
	currentLine := startLine
	readOffset := startOffset
	d.exactMemoMu.Lock()
	partial := d.lineScan
	d.exactMemoMu.Unlock()
	if partial.target == line && partial.next > readOffset && partial.position.Line >= currentLine {
		scanner = &partial.scanner
		readOffset = partial.next
		fallback = partial.position
		currentLine = fallback.Line
	}
	scanEnd := d.size
	if maxScanBytes >= 0 && maxScanBytes < d.size-readOffset {
		scanEnd = readOffset + maxScanBytes
	}
	var foundOffset int64
	emit := func(br newlines.Break) bool {
		currentLine++
		fallback.Line = currentLine
		fallback.Offset = br.End
		if currentLine == line {
			foundOffset = br.End
			return false
		}
		return true
	}

	for readOffset < scanEnd {
		if err := ctx.Err(); err != nil {
			return fallback, err
		}
		want := len(buf)
		if remaining := scanEnd - readOffset; remaining < int64(want) {
			want = int(remaining)
		}
		n, readErr := readAt(buf[:want], readOffset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return LineStartLookupResult{}, readErr
		}
		if n != want {
			return LineStartLookupResult{}, io.ErrUnexpectedEOF
		}
		if err := ctx.Err(); err != nil {
			return fallback, err
		}
		if !scanner.Scan(buf[:n], readOffset, emit) {
			d.rememberExactLineStart(line, foundOffset)
			return LineStartLookupResult{Status: LineStartLookupExact, Line: line, Offset: foundOffset, HasPosition: true}, nil
		}
		readOffset += int64(n)
		if maxScanBytes >= 0 && readOffset < d.size {
			d.exactMemoMu.Lock()
			d.lineScan = lineScanContinuation{target: line, next: readOffset, position: fallback, scanner: *scanner}
			d.exactMemoMu.Unlock()
		}
		if errors.Is(readErr, io.EOF) || n == 0 {
			break
		}
	}

	if readOffset < d.size {
		return fallback, nil
	}
	if err := ctx.Err(); err != nil {
		return fallback, err
	}
	if !scanner.Finish(emit) {
		d.rememberExactLineStart(line, foundOffset)
		return LineStartLookupResult{Status: LineStartLookupExact, Line: line, Offset: foundOffset, HasPosition: true}, nil
	}

	// A complete index said this line exists, but a full exact scan did not find
	// it. Treat that as a source/index consistency failure, never as absence.
	return LineStartLookupResult{}, fmt.Errorf("%w: completed line index expected line %d before EOF", ErrSourceChanged, line)
}

func (d *FileDocument) exactOffsetMemoFor(offset int64, floor lineindex.Entry) (exactOffsetLineMemo, bool) {
	d.exactMemoMu.Lock()
	defer d.exactMemoMu.Unlock()
	memo := d.exactOffsetMemo
	// An arbitrary offset in UTF-16 may split a code unit. Only start the
	// next scan from a complete unit, or a previously resolved line start.
	if memo.Offset%2 != 0 && (d.meta.Encoding == "UTF-16LE" || d.meta.Encoding == "UTF-16BE") {
		memo.Valid = false
	}
	if start := d.exactLineStartMemo; start.Valid && start.Offset <= offset && (!memo.Valid || memo.Offset > offset || start.Offset > memo.Offset) {
		memo = exactOffsetLineMemo{Valid: true, Line: start.Line, Offset: start.Offset}
	}
	if !memo.Valid {
		return memo, false
	}
	if memo.Offset < floor.Offset || memo.Offset > offset || memo.Line < floor.Line {
		return memo, false
	}
	return memo, true
}

func (d *FileDocument) rememberExactOffsetLine(offset int64, line int64) {
	d.exactMemoMu.Lock()
	defer d.exactMemoMu.Unlock()
	d.exactOffsetMemo = exactOffsetLineMemo{
		Valid:  true,
		Offset: offset,
		Line:   line,
	}
}

func (d *FileDocument) exactLineStartMemoFor(line int64, floor lineindex.Entry) (exactLineStartMemo, bool) {
	d.exactMemoMu.Lock()
	defer d.exactMemoMu.Unlock()
	memo := d.exactLineStartMemo
	if !memo.Valid {
		return memo, false
	}
	if memo.Line < floor.Line || memo.Line > line || memo.Offset < floor.Offset {
		return memo, false
	}
	return memo, true
}

func (d *FileDocument) rememberExactLineStart(line int64, offset int64) {
	d.exactMemoMu.Lock()
	defer d.exactMemoMu.Unlock()
	d.exactLineStartMemo = exactLineStartMemo{
		Valid:  true,
		Line:   line,
		Offset: offset,
	}
}

func takeExactScanBuffer() *[]byte {
	return exactScanBufferPool.Get().(*[]byte)
}

func releaseExactScanBuffer(buf *[]byte) {
	if buf == nil || cap(*buf) < exactScanChunkSize {
		return
	}
	*buf = (*buf)[:exactScanChunkSize]
	exactScanBufferPool.Put(buf)
}

// LineStartOffset returns the byte offset for the requested 1-based line number.
// It can scan forward from the nearest known sparse anchor even if full indexing is not complete.
func (d *FileDocument) LineStartOffset(line int64) (offset int64, ok bool, err error) {
	if line <= 0 {
		return 0, false, nil
	}
	if line == 1 {
		return 0, true, nil
	}

	startOffset := int64(0)
	currentLine := int64(1)
	if entry, found := d.idx.ApproxLineToOffset(line); found {
		startOffset = entry.Offset
		currentLine = entry.Line
		if currentLine == line {
			return startOffset, true, nil
		}
	}

	bufPtr := takeExactScanBuffer()
	defer releaseExactScanBuffer(bufPtr)
	buf := *bufPtr
	scanner := newlines.New(d.meta.Encoding)
	readOffset := startOffset
	var foundOffset int64
	found := false
	emit := func(br newlines.Break) bool {
		currentLine++
		if currentLine == line {
			foundOffset = br.End
			found = true
			return false
		}
		return true
	}

	for readOffset < d.size {
		want := len(buf)
		if remaining := d.size - readOffset; remaining < int64(want) {
			want = int(remaining)
		}
		n, readErr := d.ReadAt(buf[:want], readOffset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return 0, false, readErr
		}
		if n == 0 {
			break
		}
		if n != want {
			return 0, false, io.ErrUnexpectedEOF
		}
		scanner.Scan(buf[:n], readOffset, emit)
		if found {
			return foundOffset, true, nil
		}
		readOffset += int64(n)
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	if !found {
		scanner.Finish(emit)
	}
	if found {
		return foundOffset, true, nil
	}

	return 0, false, nil
}

// LineRangeOffsets returns a half-open byte range spanning startLine through endLine, inclusive.
func (d *FileDocument) LineRangeOffsets(startLine int64, endLine int64) (startOffset int64, endOffset int64, err error) {
	if startLine <= 0 || endLine <= 0 {
		return 0, 0, errors.New("line numbers must be positive")
	}
	if endLine < startLine {
		return 0, 0, errors.New("end line must be greater than or equal to start line")
	}

	startOffset, ok, err := d.LineStartOffset(startLine)
	if err != nil {
		return 0, 0, err
	}
	if !ok {
		return 0, 0, errors.New("start line is beyond end of file")
	}
	if endLine == startLine && startOffset >= d.size {
		return 0, 0, errors.New("start line is beyond end of file")
	}

	nextLineOffset, ok, err := d.LineStartOffset(endLine + 1)
	if err != nil {
		return 0, 0, err
	}
	if ok {
		return startOffset, nextLineOffset, nil
	}
	return startOffset, d.size, nil
}
