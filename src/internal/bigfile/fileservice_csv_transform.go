package bigfile

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"novera/internal/bigfile/plugins/csv"
	"novera/internal/bigfile/session"
)

// CsvProjectViaDialog writes a new CSV keeping only keepIndices (0-based) in the
// given order — used for drop-column and reorder.
func (s *FileService) CsvProjectViaDialog(fileID string, sourceGeneration uint64, delimiter string, keepIndices []int) (TransformResult, error) {
	opts := csv.ProjectOptions{
		StrictLines: true,
		Delimiter:   delimiterRune(delimiter),
		Columns:     append([]int(nil), keepIndices...),
	}
	if err := csv.ValidateProjectOptions(opts); err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Save projected CSV as", "projected.csv")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Project CSV", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(p csv.ProjectProgress) { progress(p.RecordsRead, "records read") }
		sum, err := runCSVTransformVerified(ctx, file.Doc, file.Path, dst, progress, func(ctx context.Context, r io.Reader, w io.Writer) (csv.ProjectSummary, error) {
			return csv.ProjectColumns(ctx, r, w, jobOpts)
		})
		if err != nil {
			return TransformResult{}, err
		}
		return TransformResult{OutputPath: dst, RecordsRead: sum.RecordsRead, RecordsWritten: sum.RecordsWritten, Note: fmt.Sprintf("%d columns kept", sum.ColumnsWritten)}, nil
	})
}

// CsvAddColumnViaDialog writes a new CSV with a constant column appended to every
// row (including the header, which becomes the value).
func (s *FileService) CsvAddColumnViaDialog(fileID string, sourceGeneration uint64, delimiter string, columnCount int, value string) (TransformResult, error) {
	opts := csv.AddColumnOptions{
		CheckAppendWidth: true,
		Delimiter:        delimiterRune(delimiter),
		Position:         columnCount,
		Value:            value,
	}
	if err := csv.ValidateAddColumnOptions(opts); err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Save CSV with added column as", "with-column.csv")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Add CSV column", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(p csv.AddColumnProgress) { progress(p.RecordsRead, "records read") }
		sum, err := runCSVTransformVerified(ctx, file.Doc, file.Path, dst, progress, func(ctx context.Context, r io.Reader, w io.Writer) (csv.AddColumnSummary, error) {
			return csv.AddColumn(ctx, r, w, jobOpts)
		})
		if err != nil {
			return TransformResult{}, err
		}
		return TransformResult{OutputPath: dst, RecordsRead: sum.RecordsRead, RecordsWritten: sum.RecordsWritten, Note: "constant column added"}, nil
	})
}

// CsvRedactColumn is one column to mask in a redaction.
type CsvRedactColumn struct {
	Index int    `json:"index"`
	Mode  string `json:"mode"` // null | fixed | hash | email
}

// CsvRedactViaDialog writes a masked copy. Partial masks and pseudonyms may
// still identify people. The input is never modified.
func (s *FileService) CsvRedactViaDialog(fileID string, sourceGeneration uint64, delimiter string, hasHeader bool, columns []CsvRedactColumn, replacement string) (TransformResult, error) {
	if len(columns) > csv.MaxTransformColumnMappings {
		return TransformResult{}, fmt.Errorf("CSV redaction has %d column mappings; maximum is %d", len(columns), csv.MaxTransformColumnMappings)
	}
	cols := make(map[int]csv.RedactMode, len(columns))
	usesHash := false
	for _, column := range columns {
		if _, duplicate := cols[column.Index]; duplicate {
			return TransformResult{}, fmt.Errorf("CSV redaction column index %d is selected more than once", column.Index)
		}
		mode := csv.RedactMode(column.Mode)
		cols[column.Index] = mode
		usesHash = usesHash || mode == csv.RedactHash
	}
	var pseudonymKey []byte
	var err error
	if usesHash {
		pseudonymKey, err = csv.NewPseudonymKey()
		if err != nil {
			return TransformResult{}, err
		}
		defer clear(pseudonymKey)
	}
	opts := csv.RedactOptions{
		Delimiter:    delimiterRune(delimiter),
		HasHeader:    hasHeader,
		Columns:      cols,
		Replacement:  replacement,
		PseudonymKey: pseudonymKey,
	}
	if err := csv.ValidateRedactOptions(opts); err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Save redacted copy as", "redacted.csv")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Redact CSV", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(r int64, _ int64) { progress(csvDataRows(r, hasHeader), "rows read") }
		sum, err := runCSVTransformVerified(ctx, file.Doc, file.Path, dst, progress, func(ctx context.Context, r io.Reader, w io.Writer) (csv.RedactSummary, error) {
			return csv.RedactColumns(ctx, r, w, jobOpts)
		})
		if err != nil {
			return TransformResult{}, err
		}
		return TransformResult{
			OutputPath:     dst,
			RecordsRead:    csvDataRows(sum.RecordsRead, hasHeader),
			RecordsWritten: csvDataRows(sum.RecordsWritten, hasHeader),
			Note:           fmt.Sprintf("%d cells masked across %d columns", sum.CellsMasked, len(cols)),
		}, nil
	})
}

// CsvFilterViaDialog writes a new CSV keeping only rows where the chosen column
// matches op/value (eq, ne, contains, gt, lt, empty, nonempty). Source untouched.
func (s *FileService) CsvFilterViaDialog(fileID string, sourceGeneration uint64, delimiter string, hasHeader bool, column int, op, value string, negate bool) (TransformResult, error) {
	opts := csv.FilterOptions{
		Delimiter: delimiterRune(delimiter),
		HasHeader: hasHeader,
		Column:    column,
		Op:        op,
		Value:     value,
		Negate:    negate,
	}
	if err := csv.ValidateFilterOptions(opts); err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Save filtered CSV as", "filtered.csv")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Filter CSV", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(r int64) { progress(csvDataRows(r, hasHeader), "rows read") }
		sum, err := runCSVTransformVerified(ctx, file.Doc, file.Path, dst, progress, func(ctx context.Context, r io.Reader, w io.Writer) (csv.TransformSummary, error) {
			return csv.FilterRows(ctx, r, w, jobOpts)
		})
		if err != nil {
			return TransformResult{}, err
		}
		return TransformResult{
			OutputPath:     dst,
			RecordsRead:    csvDataRows(sum.RecordsRead, hasHeader),
			RecordsWritten: csvDataRows(sum.RecordsWritten, hasHeader),
			Note:           "rows matching filter kept",
		}, nil
	})
}

// CsvDedupeViaDialog writes a new CSV dropping duplicate rows — by a key column
// (keyColumn>=0) or the whole row (keyColumn<0). First occurrence wins.
func (s *FileService) CsvDedupeViaDialog(fileID string, sourceGeneration uint64, delimiter string, hasHeader bool, keyColumn int) (TransformResult, error) {
	opts := csv.DedupeOptions{
		Delimiter:       delimiterRune(delimiter),
		HasHeader:       hasHeader,
		KeyColumn:       keyColumn,
		MaxDistinctKeys: csv.MaxDedupeDistinctKeys,
		MaxMemoryBytes:  csv.MaxDedupeMemoryBytes,
	}
	if err := csv.ValidateDedupeOptions(opts); err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Save deduplicated CSV as", "deduped.csv")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Deduplicate CSV", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(r int64) { progress(csvDataRows(r, hasHeader), "rows read") }
		sum, err := runCSVTransformVerified(ctx, file.Doc, file.Path, dst, progress, func(ctx context.Context, r io.Reader, w io.Writer) (csv.TransformSummary, error) {
			return csv.DedupeRows(ctx, r, w, jobOpts)
		})
		if err != nil {
			return TransformResult{}, err
		}
		dropped := sum.RecordsRead - sum.RecordsWritten
		return TransformResult{
			OutputPath:     dst,
			RecordsRead:    csvDataRows(sum.RecordsRead, hasHeader),
			RecordsWritten: csvDataRows(sum.RecordsWritten, hasHeader),
			Note:           fmt.Sprintf("%d duplicate rows removed", dropped),
		}, nil
	})
}

// CsvSampleViaDialog writes a new CSV keeping every Nth data row (header kept),
// for shrinking a huge dump to a representative slice.
func (s *FileService) CsvSampleViaDialog(fileID string, sourceGeneration uint64, delimiter string, hasHeader bool, everyN int) (TransformResult, error) {
	if everyN <= 0 {
		everyN = 10
	}
	opts := csv.SampleOptions{
		Delimiter: delimiterRune(delimiter),
		HasHeader: hasHeader,
		EveryN:    everyN,
	}
	if err := csv.ValidateSampleOptions(opts); err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Save sampled CSV as", "sampled.csv")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Sample CSV", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(r int64) { progress(csvDataRows(r, hasHeader), "rows read") }
		sum, err := runCSVTransformVerified(ctx, file.Doc, file.Path, dst, progress, func(ctx context.Context, r io.Reader, w io.Writer) (csv.TransformSummary, error) {
			return csv.SampleRows(ctx, r, w, jobOpts)
		})
		if err != nil {
			return TransformResult{}, err
		}
		return TransformResult{
			OutputPath:     dst,
			RecordsRead:    csvDataRows(sum.RecordsRead, hasHeader),
			RecordsWritten: csvDataRows(sum.RecordsWritten, hasHeader),
			Note:           fmt.Sprintf("kept every %dth row", everyN),
		}, nil
	})
}

// CsvExportJSONLViaDialog streams the CSV to newline-delimited JSON.
func (s *FileService) CsvExportJSONLViaDialog(fileID string, sourceGeneration uint64, delimiter string, hasHeader, numberKeys bool) (TransformResult, error) {
	opts := csv.JSONLOptions{
		UniqueKeys: true,
		Delimiter:  delimiterRune(delimiter),
		HasHeader:  hasHeader,
		NumberKeys: numberKeys,
	}
	if err := csv.ValidateJSONLOptions(opts); err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Export JSON Lines as", "export.jsonl")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Export JSONL", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(r int64) { progress(csvDataRows(r, hasHeader), "rows read") }
		sum, err := runCSVTransformVerified(ctx, file.Doc, file.Path, dst, progress, func(ctx context.Context, r io.Reader, w io.Writer) (csv.ExportSummary, error) {
			return csv.ExportJSONL(ctx, r, w, jobOpts)
		})
		if err != nil {
			return TransformResult{}, err
		}
		return TransformResult{OutputPath: dst, RecordsRead: csvDataRows(sum.RecordsRead, hasHeader), RecordsWritten: sum.RecordsWritten, Note: "JSON Lines"}, nil
	})
}

// The bridge reports data rows for header-aware operations. Plugin record
// counters retain their existing meaning, including the physical header.
func csvDataRows(records int64, hasHeader bool) int64 {
	if hasHeader && records > 0 {
		return records - 1
	}
	return records
}

// CsvExportSQLiteViaDialog is disabled until SQLite publication can provide
// the same atomic, no-overwrite guarantees as the other artifact transforms.
func (s *FileService) CsvExportSQLiteViaDialog(fileID string, sourceGeneration uint64, delimiter string, hasHeader bool, tableName string, typedCells bool) (TransformResult, error) {
	return TransformResult{}, csv.ErrSQLiteExportSecurePublicationUnavailable
}

// CsvExportXLSXViaDialog is disabled until workbook generation can use secure,
// exclusively owned scratch storage.
func (s *FileService) CsvExportXLSXViaDialog(fileID string, sourceGeneration uint64, delimiter string, hasHeader bool, sheetName string, typedCells bool) (TransformResult, error) {
	return TransformResult{}, csv.ErrXLSXExportSecureScratchUnavailable
}

// CsvMarkdownPreview returns the current preview as a Markdown table (for copy).
func (s *FileService) CsvMarkdownPreview(fileID, delimiter string, hasHeader bool, maxRows int) (CsvTextPreviewResult, error) {
	parsedDelimiter, err := parseCSVDelimiter(delimiter)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	maxRows = clampRequestInt(maxRows, defaultCSVPreviewRows, maxCSVPreviewRows)
	sample, err := s.csvSample(fileID)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	data, _, err := prepareCSVSample(context.Background(), sample, parsedDelimiter)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	rep, err := csv.PreviewRowsContext(context.Background(), bytes.NewReader(data), csv.PreviewOptions{
		Delimiter: parsedDelimiter,
		HasHeader: hasHeader,
		MaxBytes:  decodedSampleLimit(data),
		MaxRows:   maxRows,
	})
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	return CsvTextPreviewResult{Generation: sample.generation, Text: csv.MarkdownPreview(rep.Header, rep.Rows)}, nil
}
