package csv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

func PreviewSQLConversion(r io.Reader, opts SQLPreviewOptions) (SQLPreviewReport, error) {
	return PreviewSQLConversionContext(context.Background(), r, opts)
}

func PreviewSQLConversionContext(ctx context.Context, r io.Reader, opts SQLPreviewOptions) (SQLPreviewReport, error) {
	if r == nil {
		return SQLPreviewReport{}, errors.New("reader is required")
	}
	convertOpts, maxBytes, maxRows, err := normalizeSQLPreviewOptions(opts)
	if err != nil {
		return SQLPreviewReport{}, err
	}
	sample, err := readBoundedSampleResult(ctx, r, maxBytes)
	if err != nil {
		return SQLPreviewReport{}, err
	}
	data := sample.Data
	partialOmitted := false
	if sample.Truncated {
		data, partialOmitted, err = CompleteRecordPrefix(ctx, data, convertOpts.Delimiter, convertOpts.MaxRecordBytes, true)
		if err != nil {
			return SQLPreviewReport{}, err
		}
	}

	report := SQLPreviewReport{
		BytesScanned:    sample.BytesScanned,
		TruncatedSample: sample.Truncated,
	}
	if len(bytes.TrimSpace(data)) == 0 {
		report.Warnings = append(report.Warnings, "sample is empty")
		return report, nil
	}
	if sample.Truncated {
		report.Warnings = append(report.Warnings, fmt.Sprintf("sample limited to %d bytes", maxBytes))
	}
	if partialOmitted {
		report.Warnings = append(report.Warnings, "trailing partial record omitted from preview")
	}

	limitedInput, rowsPreviewed, err := limitedSQLPreviewInput(ctx, data, convertOpts.Delimiter, convertOpts.HasHeader, maxRows, convertOpts.MaxRecordBytes)
	if err != nil {
		return report, err
	}
	report.RowsPreviewed = rowsPreviewed
	if rowsPreviewed == 0 {
		report.Warnings = append(report.Warnings, "no data rows found in bounded sample")
	} else if rowsPreviewed == maxRows {
		report.Warnings = append(report.Warnings, fmt.Sprintf("preview limited to %d data rows", maxRows))
	}
	if !convertOpts.TextByDefault && convertOpts.IncludeCreateTable && len(convertOpts.ColumnTypes) == 0 {
		inferred, err := InferSchemaContext(ctx, bytes.NewReader(data), SchemaOptions{
			Delimiter:      convertOpts.Delimiter,
			HasHeader:      convertOpts.HasHeader,
			NullValues:     convertOpts.NullValues,
			MaxBytes:       int64(len(data)),
			MaxRows:        maxRows,
			MaxRecordBytes: convertOpts.MaxRecordBytes,
		})
		if err != nil {
			return report, err
		}
		if err := validateInferredSQLSchemaColumns(inferred.Columns); err != nil {
			return report, err
		}
		names, types := schemaColumnsForSQL(inferred.Columns)
		if len(convertOpts.Columns) == 0 {
			convertOpts.Columns = names
		}
		convertOpts.ColumnTypes = types
	}

	var out strings.Builder
	summary, err := ConvertToSQL(ctx, strings.NewReader(limitedInput), &out, convertOpts)
	if err != nil {
		return report, err
	}
	report.SQL = out.String()
	report.Summary = summary
	return report, nil
}

func normalizeSQLPreviewOptions(opts SQLPreviewOptions) (SQLConvertOptions, int64, int, error) {
	maxBytes, err := normalizeSampleByteLimit("SQL preview sample", opts.MaxBytes, DefaultPreviewMaxBytes)
	if err != nil {
		return SQLConvertOptions{}, 0, 0, err
	}
	maxRows, err := normalizeSampleRowLimit("SQL preview sample", opts.MaxRows, DefaultPreviewMaxRows)
	if err != nil {
		return SQLConvertOptions{}, 0, 0, err
	}
	convertOpts := opts.SQLConvertOptions
	convertOpts.Progress = nil
	normalized, err := normalizeSQLConvertOptions(convertOpts)
	if err != nil {
		return SQLConvertOptions{}, 0, 0, err
	}
	return normalized, maxBytes, maxRows, nil
}

func limitedSQLPreviewInput(ctx context.Context, data []byte, delimiter rune, hasHeader bool, maxRows int, maxRecordBytes int64) (string, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reader, err := newBoundedCSVReader(ctx, bytes.NewReader(data), csvReaderConfig{
		Delimiter: delimiter, MaxRecordBytes: maxRecordBytes,
		FieldsPerRecord: -1, LazyQuotes: false, StrictLines: true,
	})
	if err != nil {
		return "", 0, err
	}

	var out strings.Builder
	writer := NewRecordWriter(&out, delimiter)

	if hasHeader {
		header, err := reader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return "", 0, nil
			}
			return "", 0, err
		}
		if err := writer.Write(header); err != nil {
			return "", 0, err
		}
	}

	rows := 0
	for rows < maxRows {
		if err := ctx.Err(); err != nil {
			return "", rows, err
		}
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", rows, err
		}
		if err := writer.Write(record); err != nil {
			return "", rows, err
		}
		rows++
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return "", rows, err
	}
	return out.String(), rows, nil
}

func schemaColumnsForSQL(columns []SchemaColumn) ([]string, []string) {
	names := make([]string, len(columns))
	types := make([]string, len(columns))
	for i, column := range columns {
		names[i] = column.Name
		types[i] = column.SQLType
	}
	return names, types
}

func validateInferredSQLSchemaColumns(columns []SchemaColumn) error {
	if err := validateTransformColumnMappingCount("CSV-to-SQL inferred schema", len(columns), true); err != nil {
		return err
	}
	configStringBytes := 0
	for _, column := range columns {
		if err := addTransformConfigString(&configStringBytes, "CSV-to-SQL inferred schema", column.Name); err != nil {
			return err
		}
		if err := addTransformConfigString(&configStringBytes, "CSV-to-SQL inferred schema", column.SQLType); err != nil {
			return err
		}
	}
	return nil
}

func FormatSQLPreviewReport(report SQLPreviewReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Rows previewed: %d\n", report.RowsPreviewed)
	fmt.Fprintf(&b, "Bytes scanned: %d\n", report.BytesScanned)
	if report.Summary.Columns > 0 {
		fmt.Fprintf(&b, "Columns: %d\n", report.Summary.Columns)
	}
	if report.Summary.CreateTableWritten {
		b.WriteString("CREATE TABLE: included\n")
	}
	if report.TruncatedSample {
		b.WriteString("Sample: truncated to bounded preview window\n")
	}
	if len(report.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, warning := range report.Warnings {
			b.WriteString("- ")
			b.WriteString(warning)
			b.WriteByte('\n')
		}
	}
	b.WriteString("\nSQL preview:\n")
	if strings.TrimSpace(report.SQL) == "" {
		b.WriteString("(no SQL generated from the bounded sample)\n")
		return b.String()
	}
	b.WriteString(report.SQL)
	return b.String()
}
