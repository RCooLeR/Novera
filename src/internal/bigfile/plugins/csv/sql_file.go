package csv

import (
	"context"
	"errors"
	"io"

	"novera/internal/bigfile/fileio"
	"novera/internal/bigfile/regularfile"
)

// ConvertToSQLReaderAt converts a stable random-access source. A fresh section
// reader is used for schema inference and conversion so inference never changes
// the conversion start position. Source-generation enforcement belongs to the
// ReaderAt implementation (the FileService supplies a block-verified reader).
func ConvertToSQLReaderAt(ctx context.Context, source io.ReaderAt, size int64, w io.Writer, opts SQLConvertOptions) (SQLConvertSummary, error) {
	if source == nil {
		return SQLConvertSummary{}, errors.New("reader-at source is required")
	}
	if size < 0 {
		return SQLConvertSummary{}, errors.New("source size is negative")
	}
	if w == nil {
		return SQLConvertSummary{}, errors.New("writer is required")
	}
	normalized, err := normalizeSQLConvertOptions(opts)
	if err != nil {
		return SQLConvertSummary{}, err
	}
	opts = normalized
	if !opts.TextByDefault && opts.IncludeCreateTable && len(opts.ColumnTypes) == 0 {
		inferred, err := inferSQLSchema(io.NewSectionReader(source, 0, size), opts)
		if err != nil {
			return SQLConvertSummary{}, err
		}
		if len(opts.Columns) == 0 {
			opts.Columns = inferred.columns
		}
		opts.ColumnTypes = inferred.types
		normalized, err = normalizeSQLConvertOptions(opts)
		if err != nil {
			return SQLConvertSummary{}, err
		}
		opts = normalized
	}
	return ConvertToSQL(ctx, io.NewSectionReader(source, 0, size), w, opts)
}

func ConvertToSQLFile(ctx context.Context, inputPath, outputPath string, opts SQLConvertOptions) (_ SQLConvertSummary, retErr error) {
	if inputPath == "" {
		return SQLConvertSummary{}, errors.New("input path is required")
	}
	if outputPath == "" {
		return SQLConvertSummary{}, errors.New("output path is required")
	}
	normalized, err := normalizeSQLConvertOptions(opts)
	if err != nil {
		return SQLConvertSummary{}, err
	}
	opts = normalized

	input, err := regularfile.Open(inputPath)
	if err != nil {
		return SQLConvertSummary{}, err
	}
	defer func() { retErr = errors.Join(retErr, input.Close()) }()
	sourceInfo, err := input.Stat()
	if err != nil {
		return SQLConvertSummary{}, err
	}

	output, err := fileio.OpenAtomicOutput(outputPath, []string{inputPath}, 0o600)
	if err != nil {
		return SQLConvertSummary{}, err
	}
	defer func() { retErr = errors.Join(retErr, output.Cleanup()) }()

	summary, err := ConvertToSQLReaderAt(ctx, input, sourceInfo.Size(), output, opts)
	if err != nil {
		return summary, err
	}
	if err := validateCSVSourceFile(inputPath, input, sourceInfo); err != nil {
		return summary, err
	}
	if err := output.CommitContext(ctx); err != nil {
		return summary, err
	}
	return summary, nil
}
