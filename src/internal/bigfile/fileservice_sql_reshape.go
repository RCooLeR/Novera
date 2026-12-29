package bigfile

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"

	sqlreshape "novera/internal/bigfile/plugins/sql/reshape"
)

// SqlReshapeInsertsViaDialog rewrites INSERT row layout, streaming to a new file.
// mode "single" explodes extended INSERTs into one row each (good for line diffs);
// mode "multi" batches consecutive single-row INSERTs (good for fast re-import).
func (s *FileService) SqlReshapeInsertsViaDialog(fileID, mode string, batchSize int) (TransformResult, error) {
	batchSize = clampRequestInt(batchSize, defaultSQLBatchRows, maxSQLBatchRows)
	var m sqlreshape.Mode
	var defName string
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", string(sqlreshape.ModeSingleRow):
		m = sqlreshape.ModeSingleRow
		defName = "single-row.sql"
	case string(sqlreshape.ModeMultiRow):
		m = sqlreshape.ModeMultiRow
		defName = "batched.sql"
	default:
		return TransformResult{}, fmt.Errorf("unsupported reshape mode %q", mode)
	}
	preflight, ok := s.reg.Get(fileID)
	if !ok {
		return TransformResult{}, fmt.Errorf("unknown file id %q", fileID)
	}
	generation := preflight.Generation
	if err := validateSQLSource(preflight); err != nil {
		preflight.Release()
		return TransformResult{}, err
	}
	preflight.Release()

	dst, err := sqlSaveDialog("Save reshaped SQL as", defName)
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	sum, err := s.withFileJobResult(fileID, "Reshape SQL inserts", jobKindTransform, func(ctx context.Context, progress func(int64, string)) (sqlreshape.Summary, error) {
		current, ok := s.reg.Get(fileID)
		if !ok {
			return sqlreshape.Summary{}, fmt.Errorf("unknown file id %q", fileID)
		}
		defer current.Release()
		if err := validateSQLSource(current); err != nil {
			return sqlreshape.Summary{}, err
		}
		if current.Generation != generation {
			return sqlreshape.Summary{}, ErrOutputSourceChanged
		}
		expected, err := captureDocumentSourceExpectation(ctx, current.Doc, current.Path, func(n, _ int64) { progress(n, "bytes verified") })
		if err != nil {
			return sqlreshape.Summary{}, err
		}
		verifiedSource, err := newVerifiedDocumentReader(ctx, expected, current.Doc)
		if err != nil {
			return sqlreshape.Summary{}, err
		}
		var summary sqlreshape.Summary
		_, err = writeDataOutput(ctx, current.Doc, current.Path, dst, func(output io.Writer) error {
			digest := sha256.New()
			input := &jobContextReader{ctx: ctx, reader: io.NewSectionReader(verifiedSource, 0, expected.size), completed: expected.size, progress: progress, phase: "total bytes processed · reshaping"}
			source := io.TeeReader(sqlTextReader(input), digest)
			summary, err = sqlreshape.ReshapeInserts(ctx, source, output, sqlreshape.Options{
				Mode:      m,
				BatchSize: batchSize,
			})
			if err != nil {
				return err
			}
			var consumed [sha256.Size]byte
			copy(consumed[:], digest.Sum(nil))
			if consumed != expected.digest {
				return ErrOutputSourceChanged
			}
			return nil
		}, func(validateCtx context.Context) error {
			return expected.validateContext(validateCtx, current.Doc, func(n, _ int64) { progress(2*expected.size+n, "total bytes processed · reverifying") })
		})
		return summary, err
	})
	return transformResultAfterPublication(TransformResult{
		OutputPath:     dst,
		RecordsRead:    sum.StatementsRead,
		RecordsWritten: sum.StatementsWritten,
		Note:           sqlreshape.FormatNote(m, sum),
	}, err)
}
