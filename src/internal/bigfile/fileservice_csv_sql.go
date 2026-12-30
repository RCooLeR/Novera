package bigfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"novera/internal/bigfile/document"
	"novera/internal/bigfile/fileio"
	"novera/internal/bigfile/plugins/csv"
	"novera/internal/bigfile/session"
)

// CsvTextPreviewResult binds rendered preview text to the exact open session
// generation that supplied its bytes. Callers must echo that generation in a
// later artifact request.
type CsvTextPreviewResult struct {
	Generation uint64 `json:"generation"`
	Text       string `json:"text"`
}

// CsvToSQLPreview returns a short sample of the generated SQL.
func (s *FileService) CsvToSQLPreview(fileID, delimiter, tableName string, hasHeader, includeCreate bool) (CsvTextPreviewResult, error) {
	opts, err := csvSimpleSQLOptions(delimiter, tableName, hasHeader, includeCreate)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	sample, err := s.csvSample(fileID)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	data, _, err := prepareCSVSample(context.Background(), sample, opts.Delimiter)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	rep, err := csv.PreviewSQLConversionContext(context.Background(), bytes.NewReader(data), csv.SQLPreviewOptions{
		SQLConvertOptions: opts,
		MaxBytes:          decodedSampleLimit(data),
		MaxRows:           20,
	})
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	return CsvTextPreviewResult{Generation: sample.generation, Text: rep.SQL}, nil
}

// CsvToSQLViaDialog streams the whole CSV to a .sql file of INSERTs.
func (s *FileService) CsvToSQLViaDialog(fileID string, sourceGeneration uint64, delimiter, tableName string, hasHeader, includeCreate bool) (TransformResult, error) {
	opts, err := csvSimpleSQLOptions(delimiter, tableName, hasHeader, includeCreate)
	if err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Save MySQL script as", "export.sql")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Convert CSV to SQL", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(p csv.SQLConvertProgress) { progress(csvDataRows(p.RecordsRead, jobOpts.HasHeader), "rows read") }
		sum, err := convertCSVToSQLVerified(ctx, file.Doc, file.Path, dst, jobOpts, func(completed int64, phase string) {
			progress(completed, phase)
		})
		if err != nil {
			return TransformResult{}, err
		}
		return TransformResult{OutputPath: dst, RecordsRead: csvDataRows(sum.RecordsRead, jobOpts.HasHeader), RecordsWritten: sum.RowsWritten, Note: csvSQLStatementNote(fmt.Sprintf("table %q", sum.TableName), sum)}, nil
	})
}

func csvSimpleSQLOptions(delimiter, tableName string, hasHeader, includeCreate bool) (csv.SQLConvertOptions, error) {
	if len(tableName) > csv.MaxSQLIdentifierBytes {
		return csv.SQLConvertOptions{}, fmt.Errorf("table name exceeds the %d-byte SQL identifier input limit", csv.MaxSQLIdentifierBytes)
	}
	parsedDelimiter, err := csvSQLDelimiter(delimiter)
	if err != nil {
		return csv.SQLConvertOptions{}, err
	}
	opts := csv.SQLConvertOptions{
		TextByDefault:      true,
		Delimiter:          parsedDelimiter,
		TableName:          sqlTableName(tableName),
		HasHeader:          hasHeader,
		IncludeCreateTable: includeCreate,
	}
	if err := csv.ValidateSQLConvertOptions(opts); err != nil {
		return csv.SQLConvertOptions{}, err
	}
	return opts, nil
}

func csvSQLStatementNote(note string, summary csv.SQLConvertSummary) string {
	if summary.MaxStatementBytes > 4<<20 {
		return note + fmt.Sprintf("; largest INSERT is %d bytes; check the importer's packet limit", summary.MaxStatementBytes)
	}
	return note
}

func csvSQLDelimiter(value string) (rune, error) {
	if value == "" {
		return 0, errors.New("CSV-to-SQL delimiter is required")
	}
	delimiter := delimiterRune(value)
	if err := csv.ValidateDelimiter(delimiter); err != nil {
		return 0, err
	}
	return delimiter, nil
}

func convertCSVToSQLVerified(ctx context.Context, doc *document.FileDocument, sourcePath, destination string, opts csv.SQLConvertOptions, progress func(int64, string)) (_ csv.SQLConvertSummary, retErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := checkDataTarget(ctx, sourcePath, destination); err != nil {
		return csv.SQLConvertSummary{}, err
	}
	expected, err := captureDocumentSourceExpectation(ctx, doc, sourcePath, func(completed, _ int64) {
		if progress != nil {
			progress(completed, "verifying source")
		}
	})
	if err != nil {
		return csv.SQLConvertSummary{}, err
	}
	verified, err := newVerifiedDocumentReader(ctx, expected, doc)
	if err != nil {
		return csv.SQLConvertSummary{}, err
	}
	output, err := fileio.OpenAtomicOutput(destination, []string{sourcePath}, 0o600)
	if err != nil {
		return csv.SQLConvertSummary{}, err
	}
	defer func() {
		retErr = errors.Join(retErr, output.Cleanup())
	}()

	summary, err := csv.ConvertToSQLReaderAt(ctx, verified, verified.Size(), output, opts)
	if err != nil {
		return summary, err
	}
	if err := expected.validateContext(ctx, doc, func(completed, _ int64) {
		if progress != nil {
			progress(completed, "revalidating source")
		}
	}); err != nil {
		return summary, err
	}
	if err := output.CommitContext(ctx); err != nil {
		return summary, err
	}
	return summary, nil
}

func sqlTableName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "imported"
	}
	return name
}

// CsvSqlColumnConfig describes one output column of a CSV→SQL conversion.
type CsvSqlColumnConfig struct {
	Source  int    `json:"source"`  // 0-based source field index
	Name    string `json:"name"`    // output column name
	Type    string `json:"type"`    // SQL type; BOOLEAN also controls value validation/emission
	Include bool   `json:"include"` // whether to emit this column
}

// CsvSqlConfig is the full, flexible CSV→SQL conversion request.
type CsvSqlConfig struct {
	Delimiter     string               `json:"delimiter"`
	HasHeader     bool                 `json:"hasHeader"`
	TableName     string               `json:"tableName"`
	Columns       []CsvSqlColumnConfig `json:"columns"`
	IncludeCreate bool                 `json:"includeCreate"`
	InsertMode    string               `json:"insertMode"` // insert | ignore | replace
	BatchSize     int                  `json:"batchSize"`
	NullValues    []string             `json:"nullValues"`
	OnInvalid     string               `json:"onInvalid"` // fail | skip-row | replace
}

func csvSqlOptions(cfg CsvSqlConfig) (csv.SQLConvertOptions, error) {
	if err := validateCsvSqlConfigCollections(cfg); err != nil {
		return csv.SQLConvertOptions{}, err
	}
	parsedDelimiter, err := csvSQLDelimiter(cfg.Delimiter)
	if err != nil {
		return csv.SQLConvertOptions{}, err
	}
	var src []int
	var names, types []string
	for _, c := range cfg.Columns {
		if !c.Include {
			continue
		}
		src = append(src, c.Source)
		names = append(names, strings.TrimSpace(c.Name))
		types = append(types, c.Type)
	}
	if len(names) == 0 {
		return csv.SQLConvertOptions{}, fmt.Errorf("select at least one column to convert")
	}
	var insertMode csv.SQLInsertMode
	switch cfg.InsertMode {
	case "insert":
		insertMode = csv.SQLInsertModeInsert
	case "ignore":
		insertMode = csv.SQLInsertModeInsertIgnore
	case "replace":
		insertMode = csv.SQLInsertModeReplace
	default:
		return csv.SQLConvertOptions{}, fmt.Errorf("invalid CSV-to-SQL insert mode %q", cfg.InsertMode)
	}
	opts := csv.SQLConvertOptions{
		TextByDefault:      true,
		Delimiter:          parsedDelimiter,
		TableName:          sqlTableName(cfg.TableName),
		HasHeader:          cfg.HasHeader,
		Columns:            names,
		ColumnTypes:        types,
		SourceColumns:      src,
		IncludeCreateTable: cfg.IncludeCreate,
		InsertMode:         insertMode,
		InsertBatchSize:    cfg.BatchSize,
		NullValues:         cfg.NullValues,
		OnInvalidValue:     csv.InvalidValuePolicy(cfg.OnInvalid),
	}
	if err := csv.ValidateSQLConvertOptions(opts); err != nil {
		return csv.SQLConvertOptions{}, err
	}
	return opts, nil
}

func addCSVTransformConfigString(total *int, label, value string) error {
	remaining := csv.MaxTransformConfigStringBytes - *total
	if len(value) > remaining {
		return fmt.Errorf("%s configuration strings exceed %d-byte aggregate limit", label, csv.MaxTransformConfigStringBytes)
	}
	*total += len(value)
	return nil
}

func validateCsvSqlConfigCollections(cfg CsvSqlConfig) error {
	if len(cfg.Columns) > csv.MaxTransformColumnMappings {
		return fmt.Errorf("CSV-to-SQL config has %d column mappings; maximum is %d", len(cfg.Columns), csv.MaxTransformColumnMappings)
	}
	if len(cfg.NullValues) > csv.MaxTransformColumnMappings {
		return fmt.Errorf("CSV-to-SQL config has %d null sentinels; maximum is %d", len(cfg.NullValues), csv.MaxTransformColumnMappings)
	}
	stringBytes := 0
	for _, value := range []string{cfg.Delimiter, cfg.TableName, cfg.InsertMode, cfg.OnInvalid} {
		if err := addCSVTransformConfigString(&stringBytes, "CSV-to-SQL", value); err != nil {
			return err
		}
	}
	for i, column := range cfg.Columns {
		if column.Source < 0 {
			return fmt.Errorf("CSV-to-SQL source column %d at position %d is negative", column.Source, i)
		}
		for previous := 0; previous < i; previous++ {
			if cfg.Columns[previous].Source == column.Source {
				return fmt.Errorf("CSV-to-SQL source column %d is selected more than once", column.Source)
			}
		}
		if err := addCSVTransformConfigString(&stringBytes, "CSV-to-SQL", column.Name); err != nil {
			return err
		}
		if err := addCSVTransformConfigString(&stringBytes, "CSV-to-SQL", column.Type); err != nil {
			return err
		}
	}
	for _, value := range cfg.NullValues {
		if err := addCSVTransformConfigString(&stringBytes, "CSV-to-SQL", value); err != nil {
			return err
		}
	}
	return nil
}

// CsvToSQLConfigPreview returns a short sample of the SQL for a full config.
func (s *FileService) CsvToSQLConfigPreview(fileID string, cfg CsvSqlConfig) (CsvTextPreviewResult, error) {
	opts, err := csvSqlOptions(cfg)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	sample, err := s.csvSample(fileID)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	data, _, err := prepareCSVSample(context.Background(), sample, opts.Delimiter)
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	rep, err := csv.PreviewSQLConversionContext(context.Background(), bytes.NewReader(data), csv.SQLPreviewOptions{
		SQLConvertOptions: opts,
		MaxBytes:          decodedSampleLimit(data),
		MaxRows:           20,
	})
	if err != nil {
		return CsvTextPreviewResult{}, err
	}
	return CsvTextPreviewResult{Generation: sample.generation, Text: rep.SQL}, nil
}

// CsvToSQLConfigViaDialog streams the whole CSV to a .sql file using a full
// column-mapping config (select/rename/type, insert mode, batch, null, policy).
func (s *FileService) CsvToSQLConfigViaDialog(fileID string, sourceGeneration uint64, cfg CsvSqlConfig) (TransformResult, error) {
	opts, err := csvSqlOptions(cfg)
	if err != nil {
		return TransformResult{}, err
	}
	if err := s.csvTransformPreflight(fileID, sourceGeneration); err != nil {
		return TransformResult{}, err
	}
	dst, err := csvTransformSaveDialog("Save MySQL script as", "export.sql")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withCSVTransformJob(fileID, sourceGeneration, "Convert CSV to SQL", func(ctx context.Context, file *session.File, progress func(int64, string)) (TransformResult, error) {
		jobOpts := opts
		jobOpts.Progress = func(p csv.SQLConvertProgress) { progress(csvDataRows(p.RecordsRead, jobOpts.HasHeader), "rows read") }
		sum, err := convertCSVToSQLVerified(ctx, file.Doc, file.Path, dst, jobOpts, func(completed int64, phase string) {
			progress(completed, phase)
		})
		if err != nil {
			return TransformResult{}, err
		}
		note := fmt.Sprintf("table %q · %d rows", sum.TableName, sum.RowsWritten)
		if sum.SkippedRows > 0 || sum.SanitizedRows > 0 {
			note += fmt.Sprintf(" (%d skipped, %d sanitized)", sum.SkippedRows, sum.SanitizedRows)
		}
		note = csvSQLStatementNote(note, sum)
		return TransformResult{OutputPath: dst, RecordsRead: csvDataRows(sum.RecordsRead, jobOpts.HasHeader), RecordsWritten: sum.RowsWritten, Note: note}, nil
	})
}
