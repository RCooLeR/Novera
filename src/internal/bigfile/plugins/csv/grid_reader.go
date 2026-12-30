package csv

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// GridReader uses the same logical record and field limits as transforms.
// Browsing tolerates ragged rows and a bare quote within an unquoted field.
// The returned slice is reused on the next read.
type GridReader struct {
	table TableReader
	base  int64
}

// NewGridReader starts at a raw record boundary. Only a BOM at the very
// beginning of the file is metadata. A later U+FEFF belongs to its field.
func NewGridReader(source io.Reader, delimiter rune, offset int64) (*GridReader, error) {
	if source == nil || offset < 0 {
		return nil, errors.New("invalid table source or byte offset")
	}
	br := bufio.NewReaderSize(source, 64<<10)
	if offset == 0 {
		prefix, _ := br.Peek(len(utf8BOM))
		if bytes.HasPrefix(prefix, utf8BOM) {
			offset = int64(len(utf8BOM))
		}
		if err := skipInputBOM(br); err != nil {
			return nil, err
		}
	}
	r, err := newBoundedCSVReader(context.Background(), br, csvReaderConfig{
		Delimiter: delimiter, FieldsPerRecord: -1, LazyQuotes: true, ReuseRecord: true,
		RejectBareCR: true, RejectQuoteSuffix: true,
	})
	if err != nil {
		return nil, err
	}
	return &GridReader{table: TableReader{reader: r}, base: offset}, nil
}

// InputOffset includes the bytes skipped before parsing and excludes read-ahead.
func (g *GridReader) InputOffset() int64 {
	return g.base + g.table.reader.InputOffset()
}

// Read refuses a final unterminated quote even though the grid permits bare
// quotes elsewhere. Otherwise a malformed tail can look like a valid cell.
func (g *GridReader) Read() ([]string, error) {
	row, err := g.table.Read()
	if err != nil {
		return nil, err
	}
	source := g.table.reader.source
	if source.inQuotes && !source.afterQuote && errors.Is(source.pendingErr, io.EOF) {
		return nil, fmt.Errorf("unclosed CSV quote at the end of record %d", source.record)
	}
	for _, field := range row {
		if strings.IndexByte(field, 0) >= 0 {
			return nil, errors.New("table contains NUL bytes. Check its encoding in the large-file viewer")
		}
	}
	return row, nil
}
