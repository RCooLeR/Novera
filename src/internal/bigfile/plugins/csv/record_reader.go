package csv

import (
	"bufio"
	"bytes"
	"context"
	stdcsv "encoding/csv"
	"errors"
	"fmt"
	"io"
	"unicode"
	"unicode/utf8"
)

// MaxLogicalRecordBytes is the application hard ceiling for raw bytes in one
// CSV logical record, including embedded newlines and the terminating newline.
// Callers may request a smaller limit but cannot raise this ceiling.
const MaxLogicalRecordBytes int64 = 16 * 1024 * 1024

var (
	ErrCSVRecordTooLarge = errors.New("CSV logical record exceeds the configured byte limit")
	ErrCSVTooManyFields  = errors.New("CSV logical record exceeds the application field limit")
)

// RecordLimitError identifies the record and parser-input offset at which
// bounded parsing stopped. StartOffset is relative to the CSV bytes supplied
// after any BOM removal. ObservedBytes is the first size above LimitBytes.
type RecordLimitError struct {
	Record        int64
	StartOffset   int64
	LimitBytes    int64
	ObservedBytes int64
}

func (e *RecordLimitError) Error() string {
	return fmt.Sprintf("CSV record %d at byte offset %d exceeds the %d-byte logical-record limit (reached %d bytes)", e.Record, e.StartOffset, e.LimitBytes, e.ObservedBytes)
}

func (e *RecordLimitError) Unwrap() error { return ErrCSVRecordTooLarge }

// FieldLimitError identifies the logical record at which parsing stopped
// before encoding/csv could allocate a field slice wider than the shared hard
// ceiling. StartOffset is relative to the CSV bytes supplied after BOM removal.
type FieldLimitError struct {
	Record         int64
	StartOffset    int64
	LimitFields    int
	ObservedFields int
}

func (e *FieldLimitError) Error() string {
	return fmt.Sprintf("CSV record %d at byte offset %d exceeds the %d-field limit (reached %d fields)", e.Record, e.StartOffset, e.LimitFields, e.ObservedFields)
}

func (e *FieldLimitError) Unwrap() error { return ErrCSVTooManyFields }

func isCSVHardLimitError(err error) bool {
	return errors.Is(err, ErrCSVRecordTooLarge) || errors.Is(err, ErrCSVTooManyFields)
}

type csvReaderConfig struct {
	Delimiter          rune
	MaxRecordBytes     int64
	FieldsPerRecord    int
	LazyQuotes         bool
	TrimLeadingSpace   bool
	ReuseRecord        bool
	StrictLines        bool // reject bare CR separators and preserve single-column blanks
	RejectBareCR       bool // reject CR-only separators without changing blank-row handling
	RejectQuoteSuffix  bool // reject text after a closing quote even with LazyQuotes
	PreserveQuotedCRLF bool // retain CRLF inside quoted cells through encoding/csv
}

type boundedCSVReader struct {
	*stdcsv.Reader
	source  *logicalRecordReader
	columns int
}

// InputOffset always refers to source bytes, including when the adapter adds
// an internal CR to compensate for encoding/csv's quoted-CRLF normalization.
// The logical source never supplies bytes from the next record in advance.
func (r *boundedCSVReader) InputOffset() int64 { return r.source.absoluteBytes }

// A byte limit between CR and LF after a closing quote can make encoding/csv
// report a syntax error on the truncated record. Keep the underlying limit
// and its original record number and byte offset visible to callers.
func (r *boundedCSVReader) readError(err error) error {
	if err != nil && (isCSVHardLimitError(r.source.pendingErr) || errors.Is(r.source.pendingErr, stdcsv.ErrQuote)) {
		return r.source.pendingErr
	}
	return err
}

func (r *boundedCSVReader) Read() ([]string, error) {
	// The logical reader delivers at most one record at a time. Between
	// records the next physical line still belongs to the outer buffer.
	if r.source.strictLines && r.source.pendingErr == nil {
		if err := r.source.ctx.Err(); err != nil {
			return nil, err
		}
		line, _ := r.source.source.Peek(1)
		if len(line) > 0 && line[0] == '\r' {
			line, _ = r.source.source.Peek(2)
		}
		if len(line) > 0 && line[len(line)-1] == '\n' {
			if r.columns > 1 {
				return nil, r.readTrailingBlankLines()
			}
			if int64(len(line)) > r.source.limit {
				return nil, &RecordLimitError{Record: r.source.record, StartOffset: r.source.recordStart, LimitBytes: r.source.limit, ObservedBytes: int64(len(line))}
			}
			if _, err := r.source.source.Discard(len(line)); err != nil {
				return nil, err
			}
			r.source.absoluteBytes += int64(len(line))
			r.source.resetRecord()
			r.columns = 1
			if r.FieldsPerRecord == 0 {
				r.FieldsPerRecord = 1
			}
			return []string{""}, nil
		}
	}
	row, err := r.Reader.Read()
	if r.columns == 0 && err == nil {
		r.columns = len(row)
	}
	if r.source.bareCR {
		return nil, errors.New("CSV uses an unsupported bare carriage return outside quotes; use LF or CRLF line endings")
	}
	return row, r.readError(err)
}

// A blank multi-column record is ambiguous in the middle of a table. Only
// line endings followed by EOF are ignored; never discard a later data row.
func (r *boundedCSVReader) readTrailingBlankLines() error {
	record := r.source.record
	for {
		if err := r.source.ctx.Err(); err != nil {
			return err
		}
		line, err := r.source.source.Peek(1)
		if len(line) == 0 {
			return err
		}
		if line[0] == '\r' {
			line, _ = r.source.source.Peek(2)
		}
		if line[len(line)-1] != '\n' {
			return fmt.Errorf("CSV record %d is blank before another record, expected %d fields", record, r.columns)
		}
		if int64(len(line)) > r.source.limit {
			return &RecordLimitError{Record: r.source.record, StartOffset: r.source.recordStart, LimitBytes: r.source.limit, ObservedBytes: int64(len(line))}
		}
		if _, err := r.source.source.Discard(len(line)); err != nil {
			return err
		}
		r.source.absoluteBytes += int64(len(line))
		r.source.resetRecord()
	}
}

func (r *boundedCSVReader) ReadAll() ([][]string, error) {
	rows, err := r.Reader.ReadAll()
	return rows, r.readError(err)
}

func newBoundedCSVReader(ctx context.Context, source io.Reader, config csvReaderConfig) (*boundedCSVReader, error) {
	if source == nil {
		return nil, errors.New("CSV reader source is required")
	}
	if err := ValidateDelimiter(config.Delimiter); err != nil {
		return nil, err
	}
	limit, err := normalizeLogicalRecordLimit(config.MaxRecordBytes)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	bounded := newLogicalRecordReader(ctx, source, config.Delimiter, limit, config.LazyQuotes, config.TrimLeadingSpace)
	bounded.strictLines = config.StrictLines
	bounded.rejectBareCR = config.StrictLines || config.RejectBareCR
	bounded.rejectQuoteSuffix = config.RejectQuoteSuffix
	bounded.preserveQuotedCRLF = config.PreserveQuotedCRLF
	reader := stdcsv.NewReader(bounded)
	reader.Comma = config.Delimiter
	reader.FieldsPerRecord = config.FieldsPerRecord
	reader.LazyQuotes = config.LazyQuotes
	reader.TrimLeadingSpace = config.TrimLeadingSpace
	reader.ReuseRecord = config.ReuseRecord
	return &boundedCSVReader{Reader: reader, source: bounded}, nil
}

func normalizeLogicalRecordLimit(requested int64) (int64, error) {
	if requested < 0 {
		return 0, fmt.Errorf("CSV logical-record byte limit %d is negative", requested)
	}
	if requested == 0 {
		return MaxLogicalRecordBytes, nil
	}
	if requested > MaxLogicalRecordBytes {
		return 0, fmt.Errorf("CSV logical-record byte limit %d exceeds application maximum %d", requested, MaxLogicalRecordBytes)
	}
	return requested, nil
}

// logicalRecordReader mirrors encoding/csv's quote-state boundaries while
// yielding at most one logical record per Read call. It never retains a record;
// encoding/csv may buffer up to the validated cap, then receives a typed error.
type logicalRecordReader struct {
	ctx                context.Context
	source             *bufio.Reader
	delimiter          rune
	limit              int64
	lazyQuotes         bool
	trimLeadingSpace   bool
	strictLines        bool
	rejectBareCR       bool
	rejectQuoteSuffix  bool
	preserveQuotedCRLF bool
	bareCR             bool

	record        int64
	recordStart   int64
	recordBytes   int64
	fieldCount    int
	absoluteBytes int64
	contextBytes  int64

	fieldStart   bool
	inQuotes     bool
	afterQuote   bool
	afterQuoteCR bool

	pending         []byte
	boundaryPending bool
	pendingErr      error
}

func newLogicalRecordReader(ctx context.Context, source io.Reader, delimiter rune, limit int64, lazyQuotes, trimLeadingSpace bool) *logicalRecordReader {
	buffered, ok := source.(*bufio.Reader)
	if !ok {
		buffered = bufio.NewReaderSize(source, 32*1024)
	}
	return &logicalRecordReader{
		ctx: ctx, source: buffered, delimiter: delimiter, limit: limit,
		lazyQuotes: lazyQuotes, trimLeadingSpace: trimLeadingSpace,
		record: 1, fieldCount: 1, fieldStart: true,
	}
}

func (r *logicalRecordReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n := 0
	if len(r.pending) > 0 {
		copied := copy(p, r.pending)
		n += copied
		r.pending = r.pending[copied:]
		if len(r.pending) > 0 {
			return n, nil
		}
		if r.boundaryPending {
			r.boundaryPending = false
			return n, nil
		}
	}
	if r.pendingErr != nil {
		return n, r.pendingErr
	}
	if n == 0 {
		if read, err := r.readBufferedLine(p); read != 0 || err != nil {
			return read, err
		}
	}

	for n < len(p) {
		if r.contextBytes >= 32*1024 {
			if err := r.ctx.Err(); err != nil {
				r.pendingErr = err
				if n > 0 {
					return n, nil
				}
				return 0, err
			}
			r.contextBytes = 0
		}

		var raw [utf8.UTFMax]byte
		rn, size, rawBytes, err := r.readRawRune(&raw)
		if err != nil {
			r.pendingErr = err
			if n > 0 {
				return n, nil
			}
			return 0, err
		}
		r.absoluteBytes += int64(size)
		r.contextBytes += int64(size)
		observed := r.recordBytes + int64(size)
		if observed > r.limit {
			r.pendingErr = &RecordLimitError{
				Record: r.record, StartOffset: r.recordStart,
				LimitBytes: r.limit, ObservedBytes: observed,
			}
			if n > 0 {
				return n, nil
			}
			return 0, r.pendingErr
		}
		r.recordBytes = observed
		// encoding/csv removes the CR from every physical CRLF, even inside
		// a quoted field. Supply an extra CR only in that case so its decoded
		// value remains exact. Limits/offsets above still count original bytes.
		if r.preserveQuotedCRLF && rn == '\r' && r.inQuotes && !r.afterQuote {
			if next, _ := r.source.Peek(1); len(next) != 0 && next[0] == '\n' {
				raw[1], rawBytes = '\r', 2
			}
		}
		if r.rejectBareCR && rn == '\r' && (!r.inQuotes || r.afterQuote) {
			next, _ := r.source.Peek(1)
			if len(next) == 0 || next[0] != '\n' {
				r.bareCR = true
			}
		}
		boundary, nextField := r.consumeRune(rn)
		if r.pendingErr != nil {
			if n > 0 {
				return n, nil
			}
			return 0, r.pendingErr
		}
		if nextField {
			r.fieldCount++
			if r.fieldCount > MaxCSVFieldsPerRecord {
				r.pendingErr = &FieldLimitError{
					Record: r.record, StartOffset: r.recordStart,
					LimitFields: MaxCSVFieldsPerRecord, ObservedFields: r.fieldCount,
				}
				if n > 0 {
					return n, nil
				}
				return 0, r.pendingErr
			}
		}

		copied := copy(p[n:], raw[:rawBytes])
		n += copied
		if copied < rawBytes {
			r.pending = append(r.pending[:0], raw[copied:rawBytes]...)
			r.boundaryPending = boundary
			if boundary {
				r.resetRecord()
			}
			return n, nil
		}
		if boundary {
			r.resetRecord()
			return n, nil
		}
	}
	return n, nil
}

// readBufferedLine copies a complete physical line only when it is already
// buffered and cannot cross a limit. Each byte before LF can add at most
// one field. Longer lines and inputs needing Unicode classification use
// the rune path, which reports the exact offending byte or field.
func (r *logicalRecordReader) readBufferedLine(p []byte) (int, error) {
	if r.delimiter >= utf8.RuneSelf || r.trimLeadingSpace {
		return 0, nil
	}
	n := min(len(p), r.source.Buffered(), MaxCSVFieldsPerRecord-r.fieldCount+1,
		int(r.limit-r.recordBytes), 32*1024-int(r.contextBytes))
	if n <= 0 {
		return 0, nil
	}
	data, err := r.source.Peek(n)
	if err != nil {
		return 0, err
	}
	end := bytes.IndexByte(data, '\n')
	if end < 0 {
		return 0, nil
	}
	line := data[:end+1]
	if r.preserveQuotedCRLF && bytes.IndexByte(line, '\r') >= 0 {
		// Keep ordinary CRLF records on the buffered path. A physical newline
		// inside a quoted field needs the compensating CR from the rune path.
		if end == 0 || line[end-1] != '\r' || bytes.IndexByte(line[:end-1], '\r') >= 0 {
			return 0, nil
		}
		inside := r.inQuotes && !r.afterQuote
		if bytes.Count(line[:end-1], []byte{'"'})%2 != 0 {
			inside = !inside
		}
		if inside {
			return 0, nil
		}
	}
	// Only a final CR can be part of the line ending. Let the rune path
	// distinguish a quoted CR from a classic-Mac record separator.
	if r.rejectBareCR && end > 0 && bytes.IndexByte(line[:end-1], '\r') >= 0 {
		return 0, nil
	}
	boundary := false
	for _, c := range line {
		if c == byte(r.delimiter) || c == '"' || c == '\n' || r.afterQuote || (r.fieldStart && !r.inQuotes) {
			var field bool
			boundary, field = r.consumeRune(rune(c))
			if r.pendingErr != nil {
				return 0, r.pendingErr
			}
			if field {
				r.fieldCount++
			}
		}
	}
	copied := copy(p, line)
	_, err = r.source.Discard(copied)
	r.absoluteBytes += int64(copied)
	r.contextBytes += int64(copied)
	r.recordBytes += int64(copied)
	if boundary {
		r.resetRecord()
	}
	return copied, err
}

func (r *logicalRecordReader) readRawRune(raw *[utf8.UTFMax]byte) (rune, int, int, error) {
	rn, size, err := r.source.ReadRune()
	if err != nil {
		return 0, 0, 0, err
	}
	if rn == utf8.RuneError && size == 1 {
		if err := r.source.UnreadRune(); err != nil {
			return 0, 0, 0, err
		}
		b, err := r.source.ReadByte()
		if err != nil {
			return 0, 0, 0, err
		}
		raw[0] = b
		return rn, 1, 1, nil
	}
	n := utf8.EncodeRune(raw[:], rn)
	return rn, size, n, nil
}

func (r *logicalRecordReader) consumeRune(current rune) (recordBoundary, fieldBoundary bool) {
	if r.afterQuoteCR {
		r.afterQuoteCR = false
		if current == '\n' {
			r.inQuotes = false
			r.afterQuote = false
			return true, false
		}
		if r.lazyQuotes {
			r.afterQuote = false
			// The bare quote and CR remain inside the quoted field. Process the
			// current rune with ordinary quoted-field rules below.
		} else {
			r.inQuotes = false
			r.afterQuote = false
		}
	}

	if r.inQuotes {
		if r.afterQuote {
			switch current {
			case '"':
				r.afterQuote = false
				return false, false
			case r.delimiter:
				r.inQuotes = false
				r.afterQuote = false
				r.fieldStart = true
				return false, true
			case '\n':
				r.inQuotes = false
				r.afterQuote = false
				return true, false
			case '\r':
				r.afterQuoteCR = true
				return false, false
			default:
				if r.rejectQuoteSuffix {
					r.pendingErr = fmt.Errorf("CSV record %d has text after a closing quote: %w", r.record, stdcsv.ErrQuote)
					return false, false
				}
				r.afterQuote = false
				if !r.lazyQuotes {
					r.inQuotes = false
					r.fieldStart = current == r.delimiter
					return false, false
				}
			}
		}
		if current == '"' {
			r.afterQuote = true
		}
		return false, false
	}

	if current == '\n' {
		return true, false
	}
	if r.fieldStart {
		if current == r.delimiter {
			return false, true
		}
		if r.trimLeadingSpace && unicode.IsSpace(current) {
			return false, false
		}
		if current == '"' {
			r.inQuotes = true
			r.afterQuote = false
		} else {
			r.fieldStart = false
		}
		return false, false
	}
	if current == r.delimiter {
		r.fieldStart = true
		return false, true
	}
	return false, false
}

func (r *logicalRecordReader) resetRecord() {
	r.record++
	r.recordStart = r.absoluteBytes
	r.recordBytes = 0
	r.fieldCount = 1
	r.fieldStart = true
	r.inQuotes = false
	r.afterQuote = false
	r.afterQuoteCR = false
}
