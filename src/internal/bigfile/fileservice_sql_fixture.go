package bigfile

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"novera/internal/bigfile/document"
	sqlanalyze "novera/internal/bigfile/plugins/sql/analyze"
	sqlextract "novera/internal/bigfile/plugins/sql/extract"
	sqlreshape "novera/internal/bigfile/plugins/sql/reshape"
)

// SqlSampleFixtureViaDialog writes a small "dev fixture" dump: each table's DDL
// plus only its first rowsPerTable INSERT or REPLACE rows. Samples contain real data.
func (s *FileService) SqlSampleFixtureViaDialog(fileID string, rowsPerTable int) (TransformResult, error) {
	preflight, summary, err := s.sqlSummaryFor(fileID)
	if err != nil {
		return TransformResult{}, err
	}
	generation := preflight.Generation
	rowsPerTable = clampRequestInt(rowsPerTable, defaultSQLFixtureRows, maxSQLFixtureRows)
	plannedRanges, err := sqlextract.PlanTableRanges(summary, preflight.Doc.Size(), sqlextract.PlanOptions{})
	preflight.Release()
	if err != nil {
		return TransformResult{}, err
	}
	dst, err := sqlSaveDialog("Save dev fixture as", "fixture.sql")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}

	size, err := s.withFileJobResult(fileID, "Create SQL fixture", jobKindTransform, func(ctx context.Context, progress func(int64, string)) (int64, error) {
		current, currentSummary, err := s.sqlSummaryForGeneration(fileID, generation)
		if err != nil {
			return 0, sqlAnalysisAfterDialogError(err)
		}
		defer current.Release()
		ranges, err := sqlextract.PlanTableRanges(currentSummary, current.Doc.Size(), sqlextract.PlanOptions{})
		if err != nil {
			return 0, err
		}
		expected, err := s.analyzedSQLSource(ctx, current, progress)
		if err != nil {
			return 0, err
		}
		verifiedSource, err := newVerifiedDocumentReader(ctx, expected, current.Doc)
		if err != nil {
			return 0, err
		}
		mode, err := fixtureStringMode(verifiedSource)
		if err != nil {
			return 0, err
		}
		return writeDataOutput(ctx, current.Doc, current.Path, dst, func(out io.Writer) error {
			bw := bufio.NewWriterSize(out, 1<<20)
			if _, err := bw.WriteString(sqlextract.SlicePreamble(currentSummary) + "-- Fixture contains real source data. Independently sampled rows can omit referenced parents.\n-- REPLACE can overwrite existing rows. Import into an empty test database.\n"); err != nil {
				return err
			}
			var processed int64

			// The preamble can contain DROP, BEGIN, LOCK or session settings
			// that would outlive the sample. Emit only owned statements.
			for _, tableRange := range ranges {
				for _, schema := range schemaRegions(tableRange) {
					n, err := copyRange(ctx, bw, verifiedSource, schema[0], schema[1])
					processed += n
					progress(processed, "bytes read")
					if err != nil {
						return err
					}
					if err := bw.WriteByte('\n'); err != nil {
						return err
					}
				}
				remaining := rowsPerTable
				for _, region := range tableRange.Regions {
					if remaining <= 0 {
						break
					}
					if region.Kind == sqlanalyze.RegionCreate {
						continue
					}
					if region.Kind != sqlanalyze.RegionInsert && region.Kind != sqlanalyze.RegionReplace {
						return fmt.Errorf("table %q: fixture sampling supports only INSERT or REPLACE with VALUES", tableRange.Name)
					}
					sample, sampledRows, read, err := sampleInsertRowsCount(ctx, verifiedSource, region.StartOffset, region.EndOffset, remaining, mode)
					processed += read
					progress(processed, "bytes read")
					if err != nil {
						return fmt.Errorf("sample table %q at byte %d: %w", tableRange.Name, region.StartOffset, err)
					}
					if _, err := bw.Write(sample); err != nil {
						return err
					}
					if len(sample) > 0 && sample[len(sample)-1] != '\n' {
						if err := bw.WriteByte('\n'); err != nil {
							return err
						}
					}
					remaining -= sampledRows
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return bw.Flush()
		}, func(validateCtx context.Context) error {
			return expected.validateContext(validateCtx, current.Doc, func(n, _ int64) { progress(0, "bytes read · rechecking source "+fmtByteCount(n)) })
		})
	})
	result := TransformResult{
		OutputPath:     dst,
		RecordsWritten: int64(len(plannedRanges)),
		Note:           sqlextract.ResultNote(fmt.Sprintf("%d tables · ≤%d rows each · %s · Real data. Check foreign keys.", len(plannedRanges), rowsPerTable, fmtByteCount(size)), summary),
	}
	if err != nil {
		return transformResultAfterPublication(result, err)
	}
	return result, nil
}

// copyRange streams doc[start:end) into bw and rejects a short source.
func copyRange(ctx context.Context, bw *bufio.Writer, doc document.ReaderAtSize, start, end int64) (int64, error) {
	if doc == nil {
		return 0, errors.New("document is required")
	}
	if start < 0 || end < start || end > doc.Size() {
		return 0, fmt.Errorf("invalid copy range [%d,%d) for document size %d", start, end, doc.Size())
	}
	if end <= start {
		return 0, nil
	}
	n, err := io.Copy(bw, &jobContextReader{ctx: ctx, reader: io.NewSectionReader(doc, start, end-start)})
	if err == nil && n != end-start {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

const maxFixtureSampleBytes int64 = 8 << 20

func fixtureStringMode(r io.ReaderAt) (sqlanalyze.StringMode, error) {
	if r == nil {
		return 0, errors.New("INSERT sample reader is required")
	}
	var header [sqlanalyze.StringProbeBytes]byte
	n, err := r.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	return sqlanalyze.DetectStringMode(header[:n]), nil
}

// sampleInsertRows samples a complete VALUES prefix from doc[start:end).
// Validate even unsampled tuples and trailing clauses before publication.
func sampleInsertRows(ctx context.Context, r io.ReaderAt, start, end int64, maxRows int) ([]byte, int64, error) {
	mode, err := fixtureStringMode(r)
	if err != nil {
		return nil, 0, err
	}
	sample, _, read, err := sampleInsertRowsCount(ctx, r, start, end, maxRows, mode)
	return sample, read, err
}

func sampleInsertRowsCount(ctx context.Context, r io.ReaderAt, start, end int64, maxRows int, mode sqlanalyze.StringMode) ([]byte, int, int64, error) {
	return sampleInsertRowsCountWithLimit(ctx, r, start, end, maxRows, mode, maxFixtureSampleBytes)
}

func sampleInsertRowsCountWithLimit(ctx context.Context, r io.ReaderAt, start, end int64, maxRows int, mode sqlanalyze.StringMode, memoryLimit int64) ([]byte, int, int64, error) {
	if memoryLimit <= 0 || memoryLimit > maxFixtureSampleBytes {
		return nil, 0, 0, errors.New("invalid INSERT sample memory limit")
	}
	if r == nil {
		return nil, 0, 0, errors.New("INSERT sample reader is required")
	}
	if start < 0 || end < start {
		return nil, 0, 0, fmt.Errorf("invalid INSERT sample range [%d,%d)", start, end)
	}
	if maxRows <= 0 || maxRows > maxSQLFixtureRows {
		return nil, 0, 0, fmt.Errorf("sample row limit %d is outside 1..%d", maxRows, maxSQLFixtureRows)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}

	length := end - start
	readLength := min(length, memoryLimit)
	data := make([]byte, int(readLength))
	n, err := r.ReadAt(data, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, int64(n), err
	}
	if n != len(data) {
		return nil, 0, int64(n), io.ErrUnexpectedEOF
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, int64(n), err
	}

	// REPLACE is never merged. Stream single large statements to avoid
	// retaining millions of short tuples, even if they fit the byte cap.
	replace := len(data) >= len("replace") && bytes.EqualFold(data[:len("replace")], []byte("replace"))
	if length > readLength || length > sqlanalyze.MaxMergedInsertBytes || replace {
		tail := &io.LimitedReader{R: io.NewSectionReader(r, start+readLength, length-readLength), N: length - readLength}
		sample, rows, err := sqlreshape.SampleValuesStatement(ctx, data, tail, length, maxRows, mode)
		return sample, rows, length - tail.N, err
	}
	sample, rows, _, err := sqlreshape.SampleInsertRowsWithMode(data, maxRows, mode)
	if err != nil {
		return nil, 0, int64(n), err
	}
	if rows == 0 {
		return nil, 0, int64(n), errors.New("INSERT sample contains no complete VALUES tuples")
	}
	return sample, rows, int64(n), nil
}
