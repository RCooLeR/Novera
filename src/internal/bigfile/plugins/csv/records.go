package csv

import (
	"bufio"
	"context"
	stdcsv "encoding/csv"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// TableReader gives header-based workspace tools the same strict quote,
// record size and encoding checks as the large-file transformers.
type TableReader struct {
	reader *boundedCSVReader
}

// NewTableReader reads a rectangular UTF-8 table with an optional BOM.
func NewTableReader(r io.Reader, delimiter rune) (*TableReader, error) {
	if r == nil {
		return nil, errors.New("reader is required")
	}
	br := bufio.NewReader(r)
	if err := skipInputBOM(br); err != nil {
		return nil, err
	}
	reader, err := newBoundedCSVReader(context.Background(), br, csvReaderConfig{Delimiter: delimiter, StrictLines: true, PreserveQuotedCRLF: true})
	if err != nil {
		return nil, err
	}
	return &TableReader{reader}, nil
}

// Read returns one complete row and rejects invalid text before conversion.
func (r *TableReader) Read() ([]string, error) {
	rec, err := r.reader.Read()
	if err != nil {
		return nil, err
	}
	for i, value := range rec {
		if !utf8.ValidString(value) {
			return nil, fmt.Errorf("field %d is not UTF-8", i+1)
		}
	}
	return rec, nil
}

// RecordWriter preserves one-column rows whose only value is empty. The Go
// CSV writer normally emits a blank line, which its own reader then skips.
type RecordWriter struct {
	*stdcsv.Writer
	out *bufio.Writer
}

// NewRecordWriter encodes CSV records using LF line endings.
func NewRecordWriter(w io.Writer, delimiter rune) *RecordWriter {
	out := bufio.NewWriter(w)
	csv := stdcsv.NewWriter(out)
	csv.Comma = delimiter
	return &RecordWriter{csv, out}
}

// Write emits a complete CSV record, including an explicitly quoted empty cell.
func (w *RecordWriter) Write(record []string) error {
	if len(record) == 1 && record[0] == "" {
		_, err := w.out.WriteString("\"\"\n")
		return err
	}
	return w.Writer.Write(record)
}
