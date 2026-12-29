package csv

import (
	"bufio"
	stdcsv "encoding/csv"
	"unicode"
	"unicode/utf8"
)

// bufferedProjection borrows the encoded fields of one complete record.
// The logical reader hands encoding/csv at most one record per Read, so
// between records there are no later rows in the decoder's private buffer.
type bufferedProjection struct {
	starts   [MaxCSVFieldsPerRecord + 1]int
	lines    int
	expected int
}

func (p *bufferedProjection) adjustLineNumbers(err error) error {
	if e, ok := err.(*stdcsv.ParseError); ok && p.lines > 0 {
		adjusted := *e
		adjusted.StartLine += p.lines
		adjusted.Line += p.lines
		return &adjusted
	}
	return err
}

// writeRecord leaves the input untouched on fallback. Projection requires
// strict quotes, no trimming and variable-width rows.
func (p *bufferedProjection) writeRecord(r *logicalRecordReader, columns []int, out *bufio.Writer) (bool, error) {
	if r.delimiter >= utf8.RuneSelf || r.lazyQuotes || r.trimLeadingSpace || r.recordBytes != 0 || r.pendingErr != nil {
		return false, nil
	}
	// Cancellation is checked before each record. Bound speculative work
	// to the same interval as the rune reader, even with a larger buffer.
	n := min(r.source.Buffered(), int(r.limit), 32*1024)
	if n == 0 {
		return false, nil
	}
	data, err := r.source.Peek(n)
	if err != nil {
		return false, nil
	}
	delim := byte(r.delimiter)
	fields, size, lines := p.scan(data, delim)
	if fields == 0 || fields != p.expected {
		return false, nil
	}
	// Each span includes one ASCII separator or the final newline.
	// Defer oversized rows to the decoder for the usual record error.
	var encodedBytes int64
	for _, col := range columns {
		if col < 0 || col >= fields || !addCSVOutputBytes(&encodedBytes, int64(p.starts[col+1]-p.starts[col])) {
			return false, nil
		}
		if len(columns) == 1 && p.starts[col+1]-p.starts[col] == 1 {
			// A lone empty field requires explicit quotes.
			return false, nil
		}
	}
	for i, col := range columns {
		if i > 0 {
			if err := out.WriteByte(delim); err != nil {
				return true, err
			}
		}
		if _, err := out.Write(data[p.starts[col] : p.starts[col+1]-1]); err != nil {
			return true, err
		}
	}
	if err := out.WriteByte('\n'); err != nil {
		return true, err
	}
	// The spans are no longer needed. Discard only the bytes already peeked.
	if _, err := r.source.Discard(size); err != nil {
		return true, err
	}
	p.lines += lines
	r.absoluteBytes += int64(size)
	r.contextBytes = 0
	r.resetRecord()
	return true, nil
}

// scan accepts only records whose encoded fields can be written verbatim.
// Optional quotes, embedded CRLF, blank lines, invalid syntax and limits
// all go through the bounded decoder and standard writer instead.
func (p *bufferedProjection) scan(data []byte, delim byte) (fields, size, lines int) {
	start := 0
	for start < len(data) && fields < MaxCSVFieldsPerRecord {
		i := start
		if data[i] == '"' {
			width, embedded := quotedFieldWidth(data[start:], delim)
			if width == 0 {
				return 0, 0, 0
			}
			i += width
			lines += embedded
		} else {
			for i < len(data) && data[i] != delim && data[i] != '\n' && data[i] != '\r' {
				if data[i] == '"' {
					return 0, 0, 0
				}
				i++
			}
			if i > start && needsProjectionQuotes(data[start:i]) {
				return 0, 0, 0
			}
		}
		if i == len(data) {
			break
		}
		fields++
		p.starts[fields] = i + 1
		switch data[i] {
		case delim:
			start = i + 1
		case '\n':
			if i > 0 {
				return fields, i + 1, lines + 1
			}
			return 0, 0, 0
		case '\r':
			if i > 0 && i+1 < len(data) && data[i+1] == '\n' {
				return fields, i + 2, lines + 1
			}
			return 0, 0, 0
		default:
			return 0, 0, 0
		}
	}
	return 0, 0, 0
}

// The standard writer quotes leading whitespace and the PostgreSQL end
// marker even when the input field has no delimiter, quote or newline.
func needsProjectionQuotes(field []byte) bool {
	if field[0] <= ' ' || field[0] >= utf8.RuneSelf {
		first, _ := utf8.DecodeRune(field)
		return unicode.IsSpace(first)
	}
	return len(field) == 2 && field[0] == '\\' && field[1] == '.'
}

// quotedFieldWidth returns zero when the standard writer might change the
// field. Double quotes are escaped in pairs and embedded LF stays literal.
func quotedFieldWidth(data []byte, delim byte) (width, lines int) {
	required := false
	for i := 1; i < len(data); i++ {
		switch data[i] {
		case '\r':
			return 0, 0
		case '\n':
			lines++
			required = true
		case delim:
			required = true
		case '"':
			if i+1 < len(data) && data[i+1] == '"' {
				required = true
				i++
				continue
			}
			if required {
				return i + 1, lines
			}
			return 0, 0
		}
	}
	return 0, 0
}
