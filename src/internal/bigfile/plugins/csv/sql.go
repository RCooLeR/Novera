package csv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
)

const DefaultSQLInsertBatchSize = 500
const MaxSQLInsertBatchSize = 10_000
const MaxSQLInsertBatchBytes int64 = 64 * 1024 * 1024
const DefaultSQLInsertBatchTargetBytes int64 = 1 << 20
const DefaultSQLMaxFieldBytes = 16 * 1024 * 1024

const (
	sqlInsertTupleSeparator = ",\n  "
	sqlInsertTerminator     = ";\n"
)

var ErrSQLInsertBatchTooLarge = errors.New("encoded SQL INSERT batch exceeds byte limit")

type SQLDialect string

const SQLDialectMySQL SQLDialect = "mysql"

// SQLInsertMode is the complete allowlist of statement forms emitted by the
// CSV-to-SQL converter. Callers select a semantic mode; raw SQL prefixes are
// never accepted or interpolated.
type SQLInsertMode string

const (
	SQLInsertModeInsert       SQLInsertMode = "insert"
	SQLInsertModeInsertIgnore SQLInsertMode = "insert-ignore"
	SQLInsertModeReplace      SQLInsertMode = "replace"

	// MaxSQLIdentifierRunes is MySQL's character limit for table and column
	// identifiers. MaxSQLIdentifierBytes bounds inputs before a Unicode scan.
	MaxSQLIdentifierRunes = 64
	MaxSQLIdentifierBytes = 4 * MaxSQLIdentifierRunes
)

// InvalidValuePolicy controls what happens when a field contains a byte that
// can't be emitted safely (invalid UTF-8).
type InvalidValuePolicy string

const (
	// InvalidValueFail aborts the conversion (default — safest for correctness).
	InvalidValueFail InvalidValuePolicy = "fail"
	// InvalidValueSkipRow drops the offending record and continues.
	InvalidValueSkipRow InvalidValuePolicy = "skip-row"
	// InvalidValueReplace substitutes U+FFFD for the offending byte and continues.
	InvalidValueReplace InvalidValuePolicy = "replace"
)

type SQLConvertOptions struct {
	// TextByDefault keeps sampled types advisory. Explicit mappings are still
	// validated against every value, and text DDL uses utf8mb4 LONGTEXT.
	TextByDefault   bool
	Delimiter       rune
	TableName       string
	Dialect         SQLDialect
	Columns         []string
	HasHeader       bool
	NullValues      []string
	InsertBatchSize int
	// MaxBatchBytes bounds one complete buffered INSERT statement, including
	// identifiers, separators, and terminator. Zero uses the hard maximum.
	MaxBatchBytes int64
	// TargetBatchBytes flushes batches near this soft target. A larger complete
	// row is emitted alone, provided it still fits MaxBatchBytes.
	TargetBatchBytes   int64
	IncludeCreateTable bool
	ColumnTypes        []string
	MaxFieldBytes      int64
	MaxRecordBytes     int64
	// SourceColumns selects which input fields to emit, in output order (0-based).
	// Empty means all fields in their original order. When set, len(Columns) and
	// len(ColumnTypes) must match len(SourceColumns).
	SourceColumns []int
	// InsertMode selects INSERT (default), INSERT IGNORE, or REPLACE. The
	// converter constructs the exact SQL tokens internally.
	InsertMode SQLInsertMode
	// OnInvalidValue selects how to handle un-emittable field bytes. Empty means
	// InvalidValueFail.
	OnInvalidValue InvalidValuePolicy
	Progress       func(SQLConvertProgress)
}

type SQLConvertProgress struct {
	RecordsRead int64
	RowsWritten int64
	BytesRead   int64
}

type SQLConvertSummary struct {
	RecordsRead        int64
	RowsWritten        int64
	BytesRead          int64
	Columns            int
	TableName          string
	Dialect            SQLDialect
	Delimiter          rune
	CreateTableWritten bool
	// SkippedRows / SanitizedRows count records dropped or repaired under a
	// non-fail OnInvalidValue policy.
	SkippedRows       int64
	SanitizedRows     int64
	MaxStatementBytes int64
}

type SQLPreviewOptions struct {
	SQLConvertOptions
	MaxBytes int64
	MaxRows  int
}

type SQLPreviewReport struct {
	SQL             string
	Summary         SQLConvertSummary
	BytesScanned    int64
	RowsPreviewed   int
	TruncatedSample bool
	Warnings        []string
}

func ConvertToSQL(ctx context.Context, r io.Reader, w io.Writer, opts SQLConvertOptions) (SQLConvertSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil {
		return SQLConvertSummary{}, errors.New("reader is required")
	}
	if w == nil {
		return SQLConvertSummary{}, errors.New("writer is required")
	}
	opts, err := normalizeSQLConvertOptions(opts)
	if err != nil {
		return SQLConvertSummary{}, err
	}

	br := bufio.NewReader(r)
	if err := skipInputBOM(br); err != nil {
		return SQLConvertSummary{}, err
	}
	counting := &countingReader{r: br}
	reader, err := newBoundedCSVReader(ctx, counting, csvReaderConfig{
		Delimiter: opts.Delimiter, MaxRecordBytes: opts.MaxRecordBytes,
		FieldsPerRecord: -1, LazyQuotes: false, StrictLines: true, PreserveQuotedCRLF: true,
	})
	if err != nil {
		return SQLConvertSummary{}, err
	}

	writer := bufio.NewWriter(w)
	// Direct stream callers may inspect their own partial buffer after an error.
	// File-producing entry points stage the stream and never publish it unless
	// the complete conversion and validation succeed.
	defer func() { _ = writer.Flush() }()
	summary := SQLConvertSummary{
		TableName: opts.TableName,
		Dialect:   opts.Dialect,
		Delimiter: opts.Delimiter,
	}

	columns := append([]string(nil), opts.Columns...)
	var header []string
	var pendingRecord []string
	if opts.HasHeader {
		header, err = reader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return summary, errors.New("header row is required")
			}
			return summary, err
		}
		summary.RecordsRead++
		summary.BytesRead = counting.n
		if err := validateSQLRecordFieldSizes(header, opts.MaxFieldBytes); err != nil {
			return summary, fmt.Errorf("header row: %w", err)
		}
		if len(columns) == 0 {
			if err := validateTransformColumnMappingCount("CSV-to-SQL inferred header", len(header), true); err != nil {
				return summary, err
			}
			selected := header
			if len(opts.SourceColumns) > 0 {
				if err := validateSQLSourceColumnRange(opts.SourceColumns, len(header)); err != nil {
					return summary, err
				}
				selected = make([]string, len(opts.SourceColumns))
				for i, source := range opts.SourceColumns {
					selected[i] = header[source]
				}
			}
			if opts.TextByDefault {
				shortenMySQLHeaders(selected)
			}
			columns = normalizeSQLColumnNames(selected)
		}
	}
	if !opts.HasHeader && opts.TextByDefault && len(columns) == 0 {
		pendingRecord, err = reader.Read()
		if errors.Is(err, io.EOF) {
			return summary, errors.New("input contains no data records")
		}
		if err != nil {
			return summary, err
		}
		if len(opts.SourceColumns) > 0 {
			if err := validateSQLSourceColumnRange(opts.SourceColumns, len(pendingRecord)); err != nil {
				return summary, err
			}
			for _, source := range opts.SourceColumns {
				columns = append(columns, fmt.Sprintf("column_%d", source+1))
			}
		} else {
			for i := range pendingRecord {
				columns = append(columns, fmt.Sprintf("column_%d", i+1))
			}
		}
	}
	if len(columns) == 0 {
		return summary, errors.New("columns are required when input has no header")
	}
	if err := validateSQLIdentifiers("column", columns); err != nil {
		summary.BytesRead = counting.n
		return summary, err
	}
	columnTypes, err := resolveSQLColumnTypes(opts.ColumnTypes, len(columns))
	if err != nil {
		summary.BytesRead = counting.n
		return summary, err
	}
	if len(opts.SourceColumns) > 0 && len(opts.SourceColumns) != len(columns) {
		summary.BytesRead = counting.n
		return summary, fmt.Errorf("source-column mapping has %d positions, expected %d", len(opts.SourceColumns), len(columns))
	}
	if opts.HasHeader {
		if err := validateSQLSourceColumnRange(opts.SourceColumns, len(header)); err != nil {
			summary.BytesRead = counting.n
			return summary, err
		}
	}
	if !opts.HasHeader && len(opts.SourceColumns) > 0 {
		if pendingRecord == nil {
			pendingRecord, err = reader.Read()
		}
		if errors.Is(err, io.EOF) {
			return summary, errors.New("cannot validate source-column mapping because input has no data records")
		}
		if err != nil {
			summary.BytesRead = counting.n
			return summary, err
		}
		if err := validateSQLSourceColumnRange(opts.SourceColumns, len(pendingRecord)); err != nil {
			summary.BytesRead = counting.n
			return summary, err
		}
	}
	summary.Columns = len(columns)
	insertHeader, err := sqlInsertBatchHeader(opts.InsertMode, opts.TableName, columns)
	if err != nil {
		summary.BytesRead = counting.n
		return summary, err
	}
	batchFramingBytes := int64(len(insertHeader) + len(sqlInsertTerminator))
	if batchFramingBytes > opts.MaxBatchBytes {
		return summary, fmt.Errorf("SQL INSERT prefix and terminator require %d bytes, exceeding batch limit %d: %w", batchFramingBytes, opts.MaxBatchBytes, ErrSQLInsertBatchTooLarge)
	}
	if opts.TextByDefault {
		if _, err := writer.WriteString("SET NAMES utf8mb4;\n"); err != nil {
			return summary, err
		}
	}
	if opts.IncludeCreateTable {
		if err := writeSQLCreateTable(writer, opts.TableName, columns, columnTypes, opts.TextByDefault); err != nil {
			summary.BytesRead = counting.n
			return summary, err
		}
		summary.CreateTableWritten = true
	}

	nulls := makeSQLNullSet(opts.NullValues)
	sourceWidth := len(header)
	if sourceWidth == 0 {
		sourceWidth = len(pendingRecord)
	}
	batch := make([]string, 0, opts.InsertBatchSize)
	batchBytes := batchFramingBytes
	flushBatch := func(reportProgress bool) error {
		if len(batch) == 0 {
			return nil
		}
		if err := writeSQLInsertBatch(writer, insertHeader, batch); err != nil {
			return err
		}
		summary.RowsWritten += int64(len(batch))
		summary.MaxStatementBytes = max(summary.MaxStatementBytes, batchBytes)
		batch = batch[:0]
		batchBytes = batchFramingBytes
		summary.BytesRead = counting.n
		if reportProgress && opts.Progress != nil {
			opts.Progress(SQLConvertProgress{
				RecordsRead: summary.RecordsRead,
				RowsWritten: summary.RowsWritten,
				BytesRead:   summary.BytesRead,
			})
		}
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			summary.BytesRead = counting.n
			return summary, err
		}

		var record []string
		if pendingRecord != nil {
			record = pendingRecord
			pendingRecord = nil
		} else {
			record, err = reader.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				summary.BytesRead = counting.n
				return summary, err
			}
		}
		summary.RecordsRead++
		// Project to the selected source columns in output order. A ragged row
		// that omits a selected field fails instead of manufacturing an empty one.
		row := record
		if len(opts.SourceColumns) > 0 {
			if err := validateSQLSourceColumnRange(opts.SourceColumns, len(record)); err != nil {
				summary.BytesRead = counting.n
				return summary, fmt.Errorf("record %d: %w", summary.RecordsRead, err)
			}
			if len(record) != sourceWidth {
				return summary, fmt.Errorf("record %d has %d fields, expected %d", summary.RecordsRead, len(record), sourceWidth)
			}
			row = make([]string, len(opts.SourceColumns))
			for i, si := range opts.SourceColumns {
				row[i] = record[si]
			}
		}
		if len(row) != len(columns) {
			summary.BytesRead = counting.n
			return summary, fmt.Errorf("record %d has %d fields, expected %d", summary.RecordsRead, len(row), len(columns))
		}
		if err := validateSQLRecordFieldSizes(row, opts.MaxFieldBytes); err != nil {
			summary.BytesRead = counting.n
			return summary, fmt.Errorf("record %d: %w", summary.RecordsRead, err)
		}

		tuple, skip, sanitized, err := sqlValuesTuple(row, nulls, columnTypes, opts.OnInvalidValue)
		if err != nil {
			summary.BytesRead = counting.n
			return summary, fmt.Errorf("record %d: %w", summary.RecordsRead, err)
		}
		if skip {
			summary.SkippedRows++
			continue
		}
		if sanitized {
			summary.SanitizedRows++
		}
		tupleBytes := int64(len(tuple))
		if tupleBytes > opts.MaxBatchBytes-batchFramingBytes {
			summary.BytesRead = counting.n
			return summary, fmt.Errorf("record %d encodes to %d SQL bytes plus %d framing bytes, exceeding batch limit %d: %w", summary.RecordsRead, tupleBytes, batchFramingBytes, opts.MaxBatchBytes, ErrSQLInsertBatchTooLarge)
		}
		if len(batch) > 0 {
			separatorBytes := int64(len(sqlInsertTupleSeparator))
			remaining := min(opts.MaxBatchBytes, opts.TargetBatchBytes) - batchBytes
			if remaining < separatorBytes || tupleBytes > remaining-separatorBytes {
				if err := flushBatch(true); err != nil {
					summary.BytesRead = counting.n
					return summary, err
				}
			}
		}
		if len(batch) > 0 {
			batchBytes += int64(len(sqlInsertTupleSeparator))
		}
		batch = append(batch, tuple)
		batchBytes += tupleBytes
		if len(batch) >= opts.InsertBatchSize {
			if err := flushBatch(true); err != nil {
				summary.BytesRead = counting.n
				return summary, err
			}
		}
	}
	if err := flushBatch(false); err != nil {
		summary.BytesRead = counting.n
		return summary, err
	}
	if err := writer.Flush(); err != nil {
		summary.BytesRead = counting.n
		return summary, err
	}
	summary.BytesRead = counting.n
	if opts.Progress != nil {
		opts.Progress(SQLConvertProgress{
			RecordsRead: summary.RecordsRead,
			RowsWritten: summary.RowsWritten,
			BytesRead:   summary.BytesRead,
		})
	}
	return summary, nil
}
