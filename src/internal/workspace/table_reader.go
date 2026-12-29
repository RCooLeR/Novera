package workspace

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/xuri/excelize/v2"

	"novera/internal/bigfile/plugins/csv"
)

// tableIter streams the records of a tabular file (header consumed separately).
type tableIter struct {
	next  func() ([]string, bool, error) // (record, ok, err); ok=false at EOF
	close func()
	sheet string
	delim string // resolved CSV/TSV delimiter name; "" for XLSX
}

// openTableIter opens a tabular file for streaming. For CSV/TSV, delim overrides
// the field separator ("comma"|"semicolon"|"tab"|"pipe"); "" auto-detects it
// from the first line.
func openTableIter(abs, rel, delim string) ([]string, *tableIter, error) {
	ext := strings.ToLower(filepath.Ext(rel))
	switch ext {
	case ".xlsx", ".xlsm":
		f, err := openWorkbookWithLimits(abs, maxXlsxBytes, maxXlsxUncompressedBytes, maxXlsxXMLMemoryBytes)
		if err != nil {
			return nil, nil, err
		}
		sheets := f.GetSheetList()
		if len(sheets) == 0 {
			_ = f.Close()
			return nil, nil, errors.New("workbook has no sheets")
		}
		sheet := sheets[0]
		rowIter, err := f.Rows(sheet)
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		next := func() (cols []string, ok bool, err error) {
			// Keep unexpected spreadsheet parser failures within this iterator
			// even after the upstream shared-string index fixes: callers close both
			// resources on an error, including while consuming the header below.
			defer func() {
				if recover() != nil {
					cols, ok, err = nil, false, errors.New("invalid workbook row: the spreadsheet parser rejected malformed cell data")
				}
			}()
			if !rowIter.Next() {
				return nil, false, rowIter.Error()
			}
			cols, e := rowIter.Columns()
			if e != nil {
				return nil, false, e
			}
			return cols, true, nil
		}
		closer := func() { _ = rowIter.Close(); _ = f.Close() }
		header, ok, err := next()
		if err != nil {
			closer()
			return nil, nil, err
		}
		if !ok {
			header = nil
		}
		return header, &tableIter{next: next, close: closer, sheet: sheet}, nil
	case ".csv", ".tsv":
		f, err := os.Open(abs)
		if err != nil {
			return nil, nil, err
		}
		// Sniff the start to pick (or honour an override of) the delimiter, then
		// rewind so the reader sees the whole file.
		sniff := make([]byte, 64<<10)
		n, _ := io.ReadFull(f, sniff)
		comma, delimName := resolveDelimiter(delim, ext, sniff[:n])
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		r, err := csv.NewGridReader(f, comma, 0)
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		next := csvNext(r)
		header, ok, err := next()
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		if ok {
			header = append([]string(nil), header...) // copy out of the reused buffer
		} else {
			header = nil
		}
		return header, &tableIter{next: next, close: func() { _ = f.Close() }, delim: delimName}, nil
	}
	return nil, nil, fmt.Errorf("not a tabular file: %s", ext)
}

func csvNext(r *csv.GridReader) func() ([]string, bool, error) {
	return func() ([]string, bool, error) {
		row, err := r.Read()
		if err == io.EOF {
			return nil, false, nil
		}
		return row, err == nil, err
	}
}

func openWorkbookWithLimits(abs string, compressedLimit, uncompressedLimit, xmlMemoryLimit int64) (*excelize.File, error) {
	if compressedLimit < 0 || uncompressedLimit <= 0 || xmlMemoryLimit <= 0 || xmlMemoryLimit > uncompressedLimit {
		return nil, errors.New("invalid workbook acquisition limits")
	}
	data, _, err := readRegularFileBounded(abs, compressedLimit)
	if err != nil {
		return nil, err
	}
	if err := validateWorkbookArchive(data, uncompressedLimit, maxXlsxArchiveEntries); err != nil {
		return nil, err
	}
	return excelize.OpenReader(bytes.NewReader(data), excelize.Options{
		UnzipSizeLimit:    uncompressedLimit,
		UnzipXMLSizeLimit: xmlMemoryLimit,
	})
}

// validateWorkbookArchive measures actual decompressed bytes from the immutable
// snapshot rather than trusting ZIP header sizes. This both enforces the
// aggregate ceiling against forged size metadata and makes Excelize's later
// header-based limit a defense-in-depth check.
func validateWorkbookArchive(data []byte, uncompressedLimit int64, entryLimit int) error {
	if uncompressedLimit <= 0 || entryLimit <= 0 {
		return errors.New("invalid workbook archive limits")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("invalid workbook archive: %w", err)
	}
	if len(zr.File) > entryLimit {
		return fmt.Errorf("workbook archive has %d entries; limit is %d", len(zr.File), entryLimit)
	}
	remaining := uncompressedLimit
	for _, entry := range zr.File {
		if entry.UncompressedSize64 > uint64(remaining) {
			return fmt.Errorf("workbook expands beyond the %d-byte limit", uncompressedLimit)
		}
		r, err := entry.Open()
		if err != nil {
			return fmt.Errorf("open workbook archive entry %q: %w", entry.Name, err)
		}
		written, copyErr := io.Copy(io.Discard, io.LimitReader(r, remaining+1))
		closeErr := r.Close()
		if written > remaining {
			return fmt.Errorf("workbook expands beyond the %d-byte limit", uncompressedLimit)
		}
		if copyErr != nil {
			return fmt.Errorf("validate workbook archive entry %q: %w", entry.Name, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close workbook archive entry %q: %w", entry.Name, closeErr)
		}
		remaining -= written
	}
	return nil
}

// delimiters maps a name to its rune, in tie-break preference order.
var delimiters = []struct {
	name string
	r    rune
}{{"comma", ','}, {"semicolon", ';'}, {"tab", '\t'}, {"pipe", '|'}}

// resolveDelimiter returns the field separator and its name. A recognized
// override wins; otherwise it's auto-detected from the first line of sniff,
// falling back to tab for .tsv and comma otherwise.
func resolveDelimiter(override, ext string, sniff []byte) (rune, string) {
	switch strings.ToLower(strings.TrimSpace(override)) {
	case "comma", ",":
		return ',', "comma"
	case "semicolon", ";":
		return ';', "semicolon"
	case "tab", "\t", "\\t":
		return '\t', "tab"
	case "pipe", "|":
		return '|', "pipe"
	}
	line := sniff
	if i := bytes.IndexByte(sniff, '\n'); i >= 0 {
		line = sniff[:i]
	}
	bestName, bestR, bestN := "", ' ', 0
	for _, d := range delimiters {
		if c := bytes.Count(line, []byte(string(d.r))); c > bestN {
			bestN, bestR, bestName = c, d.r, d.name
		}
	}
	if bestN == 0 {
		if ext == ".tsv" {
			return '\t', "tab"
		}
		return ',', "comma"
	}
	return bestR, bestName
}

func clampCols(header []string) []string {
	if len(header) > maxTableCols {
		header = header[:maxTableCols]
	}
	return append([]string{}, header...)
}

// normalizeRow copies rec into a fixed-width row (safe to store even when the
// reader reuses its record buffer).
func normalizeRow(rec []string, ncols int) []string {
	cells := make([]string, ncols)
	for i := 0; i < ncols && i < len(rec); i++ {
		cells[i] = rec[i]
	}
	return cells
}

func validateTableCells(rec []string, ncols int) error {
	if ncols > len(rec) {
		ncols = len(rec)
	}
	for i := 0; i < ncols; i++ {
		if len(rec[i]) > tableCellMaxBytes {
			return fmt.Errorf("table cell %d is %d bytes; limit is %d", i+1, len(rec[i]), tableCellMaxBytes)
		}
	}
	return nil
}

// tableRowBytes conservatively estimates retained/serialized row bytes. The
// fixed per-string allowance accounts for slice/string headers in addition to
// UTF-8 payload bytes; overflow fails closed.
func tableRowBytes(row []string) (int, error) {
	total := len(row) * 16
	for i, cell := range row {
		if len(cell) > tableCellMaxBytes {
			return 0, fmt.Errorf("table cell %d is %d bytes; limit is %d", i+1, len(cell), tableCellMaxBytes)
		}
		if total > tableResultMaxBytes-len(cell) {
			return 0, errors.New("table row byte accounting overflow")
		}
		total += len(cell)
	}
	return total, nil
}
