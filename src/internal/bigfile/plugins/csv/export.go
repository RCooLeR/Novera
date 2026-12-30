package csv

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"novera/internal/bigfile/fileio"
	"novera/internal/bigfile/regularfile"
)

// JSONLOptions configures a CSV → JSON Lines export.
type JSONLOptions struct {
	Delimiter      rune
	HasHeader      bool
	UniqueKeys     bool // suffix duplicate object keys in column order
	NumberKeys     bool // emit numeric-looking cells as JSON numbers, not strings
	MaxRecordBytes int64
	Progress       func(records int64)
}

// ExportSummary reports a tabular export result.
type ExportSummary struct {
	RecordsRead    int64
	RecordsWritten int64
}

// ExportJSONLFile streams a CSV to newline-delimited JSON (one object per data
// row). Keys come from the header row, or col1, col2, … when there is none.
func normalizeJSONLOptions(opts JSONLOptions) (JSONLOptions, error) {
	if opts.Delimiter == 0 {
		opts.Delimiter = ','
	}
	if err := ValidateDelimiter(opts.Delimiter); err != nil {
		return opts, err
	}
	limit, err := normalizeLogicalRecordLimit(opts.MaxRecordBytes)
	if err != nil {
		return opts, err
	}
	opts.MaxRecordBytes = limit
	return opts, nil
}

// ValidateJSONLOptions validates export configuration without opening a source
// or destination.
func ValidateJSONLOptions(opts JSONLOptions) error {
	_, err := normalizeJSONLOptions(opts)
	return err
}

// ExportJSONL streams records between caller-owned streams. File publication
// and source-generation validation remain the caller's responsibility.
func ExportJSONL(ctx context.Context, r io.Reader, w io.Writer, opts JSONLOptions) (ExportSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil {
		return ExportSummary{}, errors.New("reader is required")
	}
	if w == nil {
		return ExportSummary{}, errors.New("writer is required")
	}
	normalized, err := normalizeJSONLOptions(opts)
	if err != nil {
		return ExportSummary{}, err
	}
	opts = normalized

	br := bufio.NewReader(r)
	if err := skipInputBOM(br); err != nil {
		return ExportSummary{}, err
	}
	reader, err := newBoundedCSVReader(ctx, br, csvReaderConfig{
		Delimiter: opts.Delimiter, MaxRecordBytes: opts.MaxRecordBytes,
		FieldsPerRecord: 0, LazyQuotes: false, StrictLines: true, PreserveQuotedCRLF: true,
	})
	if err != nil {
		return ExportSummary{}, err
	}

	var sum ExportSummary
	var firstData []string
	var keys []string
	first, readErr := reader.Read()
	if errors.Is(readErr, io.EOF) {
		if opts.HasHeader {
			return sum, errors.New("JSONL export requires the configured header row")
		}
	} else if readErr != nil {
		return sum, readErr
	} else {
		sum.RecordsRead++
		if opts.HasHeader {
			keys, err = jsonlColumnKeys(first, opts.UniqueKeys)
		} else {
			keys, err = jsonlColumnKeys(make([]string, len(first)), false)
			if err == nil {
				err = validateJSONLRecord(first, sum.RecordsRead)
			}
			firstData = first
		}
		if err != nil {
			return sum, err
		}
	}

	bw := bufio.NewWriterSize(w, 1<<20)
	// Preserve source column order. A map would sort the keys on every row.
	var encoded bytes.Buffer
	enc := json.NewEncoder(&encoded)
	enc.SetEscapeHTML(false)
	for i, key := range keys {
		encoded.Reset()
		if err := enc.Encode(key); err != nil {
			return sum, err
		}
		keys[i] = strings.TrimSuffix(encoded.String(), "\n") + ":"
	}
	writeRecord := func(rec []string) error {
		if err := validateJSONLRecord(rec, sum.RecordsRead); err != nil {
			return err
		}
		if err := bw.WriteByte('{'); err != nil {
			return err
		}
		for i, cell := range rec {
			if i != 0 {
				if err := bw.WriteByte(','); err != nil {
					return err
				}
			}
			if _, err := bw.WriteString(keys[i]); err != nil {
				return err
			}
			var value any = cell
			if opts.NumberKeys {
				value = maybeNumber(cell)
			}
			encoded.Reset()
			if err := enc.Encode(value); err != nil {
				return err
			}
			if _, err := bw.Write(bytes.TrimSuffix(encoded.Bytes(), []byte{'\n'})); err != nil {
				return err
			}
		}
		if _, err := bw.WriteString("}\n"); err != nil {
			return err
		}
		sum.RecordsWritten++
		return nil
	}
	if firstData != nil {
		if err := writeRecord(firstData); err != nil {
			return sum, err
		}
	}
	for {
		if err := contextErr(ctx); err != nil {
			return sum, err
		}
		rec, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return sum, err
		}
		sum.RecordsRead++
		reportEvery(opts.Progress, sum.RecordsRead, 50000)
		if err := writeRecord(rec); err != nil {
			return sum, err
		}
	}
	if err := bw.Flush(); err != nil {
		return sum, err
	}
	return sum, contextErr(ctx)
}

// ExportJSONLFile publishes only a complete output and refuses existing
// destinations and aliases of the source.
func ExportJSONLFile(ctx context.Context, srcPath, dstPath string, opts JSONLOptions) (_ ExportSummary, retErr error) {
	normalized, err := normalizeJSONLOptions(opts)
	if err != nil {
		return ExportSummary{}, err
	}
	opts = normalized
	input, err := regularfile.Open(srcPath)
	if err != nil {
		return ExportSummary{}, err
	}
	defer func() { retErr = errors.Join(retErr, input.Close()) }()
	output, err := fileio.OpenAtomicOutput(dstPath, []string{srcPath}, 0o600)
	if err != nil {
		return ExportSummary{}, err
	}
	defer func() { retErr = errors.Join(retErr, output.Cleanup()) }()

	summary, err := ExportJSONL(ctx, input, output, opts)
	if err != nil {
		return summary, err
	}
	if err := output.CommitContext(ctx); err != nil {
		return summary, err
	}
	return summary, nil
}

func jsonlColumnKeys(header []string, unique bool) ([]string, error) {
	keys := make([]string, len(header))
	seen := make(map[string]int, len(header))
	reserved := make(map[string]bool, len(header))
	for _, key := range header {
		if strings.TrimSpace(key) != "" {
			reserved[key] = true
		}
	}
	next := make(map[string]int)
	for i := range header {
		key := header[i]
		if !utf8.ValidString(key) {
			return nil, fmt.Errorf("JSONL header column %d is not valid UTF-8", i+1)
		}
		if strings.TrimSpace(key) == "" {
			key = fmt.Sprintf("col%d", i+1)
		}
		if unique {
			base := key
			generated := strings.TrimSpace(header[i]) == ""
			for {
				if _, exists := seen[key]; !exists && (!generated || !reserved[key]) {
					break
				}
				next[base]++
				key = fmt.Sprintf("%s_%d", base, next[base]+1)
				generated = true
			}
		}
		if previous, exists := seen[key]; exists {
			return nil, fmt.Errorf("JSONL object key %q is derived by both CSV columns %d and %d", key, previous+1, i+1)
		}
		seen[key] = i
		keys[i] = key
	}
	return keys, nil
}

func validateJSONLRecord(record []string, recordNumber int64) error {
	for column, cell := range record {
		if !utf8.ValidString(cell) {
			return fmt.Errorf("CSV record %d column %d is not valid UTF-8 for JSONL export", recordNumber, column+1)
		}
	}
	return nil
}

// maybeNumber emits only exact JSON-number tokens. json.Number preserves every
// source digit and exponent byte without a float64 round trip. Tokens with a
// leading plus, signed/unsigned leading zeros, whitespace, NaN, or Inf remain
// strings because converting them would change their identity or JSON spelling.
func maybeNumber(s string) any {
	if isExactJSONNumber(s) {
		return json.Number(s)
	}
	return s
}

func isExactJSONNumber(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	i := 0
	if value[i] == '-' {
		i++
		if i == len(value) {
			return false
		}
	}
	if value[i] == '0' {
		i++
		if i < len(value) && value[i] >= '0' && value[i] <= '9' {
			return false
		}
	} else {
		if value[i] < '1' || value[i] > '9' {
			return false
		}
		for i < len(value) && value[i] >= '0' && value[i] <= '9' {
			i++
		}
	}
	if i < len(value) && value[i] == '.' {
		i++
		start := i
		for i < len(value) && value[i] >= '0' && value[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
	}
	if i < len(value) && (value[i] == 'e' || value[i] == 'E') {
		i++
		if i < len(value) && (value[i] == '+' || value[i] == '-') {
			i++
		}
		start := i
		for i < len(value) && value[i] >= '0' && value[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
	}
	return i == len(value)
}

// MarkdownPreview renders a small set of rows as a GitHub-flavored Markdown
// table. Used for "copy as Markdown" of the current preview (bounded).
func MarkdownPreview(header []string, rows [][]string) string {
	cols := len(header)
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return ""
	}
	var b strings.Builder
	escape := strings.NewReplacer("\\", "\\\\", "|", "\\|", "\r", " ", "\n", " ", "<", "&lt;", ">", "&gt;", "`", "\\`", "[", "\\[", "]", "\\]", "*", "\\*", "_", "\\_")
	cell := func(r []string, i int) string {
		v := ""
		if i < len(r) {
			v = r[i]
		}
		return escape.Replace(v)
	}
	// header
	b.WriteByte('|')
	for i := 0; i < cols; i++ {
		h := fmt.Sprintf("col%d", i+1)
		if i < len(header) && strings.TrimSpace(header[i]) != "" {
			h = header[i]
		}
		b.WriteByte(' ')
		b.WriteString(escape.Replace(h))
		b.WriteString(" |")
	}
	b.WriteByte('\n')
	// separator
	b.WriteByte('|')
	for i := 0; i < cols; i++ {
		b.WriteString(" --- |")
	}
	b.WriteByte('\n')
	// rows
	for _, r := range rows {
		b.WriteByte('|')
		for i := 0; i < cols; i++ {
			b.WriteByte(' ')
			b.WriteString(cell(r, i))
			b.WriteString(" |")
		}
		b.WriteByte('\n')
	}
	return b.String()
}
