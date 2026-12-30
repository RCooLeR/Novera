package bigfile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"

	"novera/internal/bigfile/replace"
	"novera/internal/bigfile/session"
)

type sqlReplaceJobSummary struct {
	replace.SQLReplaceReport
	BytesWritten int64
}

// SqlReplaceViaDialog streams a serialization-aware plain replacement to a new file.
// It updates decoded single-quoted SQL values only, recalculates native
// PHP/WordPress serialized lengths, and never modifies the source.
func (s *FileService) SqlReplaceViaDialog(fileID, find, replaceWith string, regex, caseInsensitive, wholeWord bool) (TransformResult, error) {
	if regex {
		return TransformResult{}, ErrSQLRegexReplaceUnsupported
	}
	if strings.TrimSpace(find) == "" {
		return TransformResult{}, errors.New("enter text to find")
	}
	if len(find) > replace.MaxSQLReplacePatternBytes {
		return TransformResult{}, fmt.Errorf("find text has %d bytes, maximum is %d", len(find), replace.MaxSQLReplacePatternBytes)
	}
	if len(replaceWith) > replace.MaxSQLReplaceReplacementBytes {
		return TransformResult{}, fmt.Errorf("replacement text has %d bytes, maximum is %d", len(replaceWith), replace.MaxSQLReplaceReplacementBytes)
	}
	if strings.ContainsAny(replaceWith, "\\\x00\x1a") {
		return TransformResult{}, errors.New("replacement text cannot include backslashes, NUL or Control-Z")
	}

	preflight, ok := s.reg.Get(fileID)
	if !ok {
		return TransformResult{}, fmt.Errorf("unknown file id %q", fileID)
	}
	generation := preflight.Generation
	if err := validateSQLReplaceCapability(preflight); err != nil {
		preflight.Release()
		return TransformResult{}, err
	}
	preflight.Release()

	dst, err := sqlSaveDialog("Save replaced SQL copy as", "replaced.sql")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}

	summary, err := s.withFileJobResult(fileID, "Replace SQL text", jobKindTransform, func(ctx context.Context, progress func(int64, string)) (sqlReplaceJobSummary, error) {
		current, ok := s.reg.Get(fileID)
		if !ok {
			return sqlReplaceJobSummary{}, fmt.Errorf("unknown file id %q", fileID)
		}
		defer current.Release()
		if current.Generation != generation {
			return sqlReplaceJobSummary{}, ErrOutputSourceChanged
		}
		if err := validateSQLReplaceCapability(current); err != nil {
			return sqlReplaceJobSummary{}, err
		}

		expected, err := captureDocumentSourceExpectation(ctx, current.Doc, current.Path, func(completed, _ int64) {
			progress(completed, "verifying source")
		})
		if err != nil {
			return sqlReplaceJobSummary{}, err
		}
		verifiedSource, err := newVerifiedDocumentReader(ctx, expected, current.Doc)
		if err != nil {
			return sqlReplaceJobSummary{}, err
		}

		var report replace.SQLReplaceReport
		streamVerified := false
		written, err := writeDataOutput(ctx, current.Doc, current.Path, dst, func(output io.Writer) error {
			checked, spaceErr := replace.NewSQLSpaceWriter(output, dst)
			if spaceErr != nil {
				return spaceErr
			}
			streamDigest := sha256.New()
			// The replacement parser validates UTF-8 and reports source offsets.
			source := io.TeeReader(&sqlLineReader{reader: io.NewSectionReader(verifiedSource, 0, expected.size)}, streamDigest)
			report, err = replace.ReplaceSQLPlainWithReport(ctx, source, checked, expected.size, []byte(find), []byte(replaceWith), replace.BatchOptions{
				CaseInsensitive: caseInsensitive,
				WholeWord:       wholeWord,
				Progress: func(p replace.Progress) {
					progress(expected.size+p.BytesProcessed, fmt.Sprintf("total bytes processed · %d replacements", p.Matches))
				},
			})
			if err != nil {
				return err
			}
			var got [sha256.Size]byte
			copy(got[:], streamDigest.Sum(nil))
			if got != expected.digest {
				return ErrOutputSourceChanged
			}
			streamVerified = true
			return nil
		}, func(ctx context.Context) error {
			if !streamVerified {
				return ErrOutputSourceChanged
			}
			return expected.validateContext(ctx, current.Doc, func(completed, _ int64) {
				progress(2*expected.size+completed, "total bytes processed · revalidating source")
			})
		})
		return sqlReplaceJobSummary{SQLReplaceReport: report, BytesWritten: written}, err
	})
	return transformResultAfterPublication(TransformResult{
		OutputPath:     dst,
		RecordsWritten: summary.Matches,
		Note:           sqlReplaceNote(summary.SQLReplaceReport),
	}, err)
}

func sqlReplaceNote(report replace.SQLReplaceReport) string {
	note := fmt.Sprintf("Replacements %d · Single-quoted values checked %d · Skipped quoted or bracketed regions %d · Binary literals skipped %d · Comments skipped %d.",
		report.Matches, report.TextLiterals, report.QuotedRegions, report.BinaryLiterals, report.Comments)
	if report.ExecutableComments > 0 {
		note += fmt.Sprintf(" Executable SQL comments left unchanged %d · Containing search text %d.", report.ExecutableComments, report.MatchingExecutableComments)
	}
	return note + " PHP keys and class names preserved, serialized byte lengths recalculated where applicable."
}

func validateSQLReplaceCapability(file *session.File) error {
	if file == nil || file.Doc == nil {
		return errors.New("SQL source is required")
	}
	metadata := file.Doc.Metadata()
	if metadata.EncodingOverride != "" {
		return errViewerEncodingOverride
	}
	if file.HasStagedEdits() {
		return errStagedDataSource
	}
	if metadata.Binary || !strings.EqualFold(metadata.Encoding, "UTF-8") || !strings.EqualFold(metadata.FileType, "SQL") {
		return fmt.Errorf("%w (detected %s, encoding %s)", ErrSQLReplaceEncodingUnsupported, metadata.FileType, metadata.Encoding)
	}
	return nil
}
