package bigfile

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"novera/internal/bigfile/document"
	"novera/internal/bigfile/fileio"
	sqlanalyze "novera/internal/bigfile/plugins/sql/analyze"
	sqlextract "novera/internal/bigfile/plugins/sql/extract"
)

// SqlExtractTableViaDialog writes one table's exact analyzed
// CREATE/INSERT/REPLACE regions to a chosen output file. Surrounding session
// and unrelated SQL is deliberately omitted.
func (s *FileService) SqlExtractTableViaDialog(fileID string, tableName string) (TransformResult, error) {
	if err := validateSQLTableSelection(tableName, false); err != nil {
		return TransformResult{}, err
	}
	preflight, summary, err := s.sqlSummaryFor(fileID)
	if err != nil {
		return TransformResult{}, err
	}
	generation := preflight.Generation
	planned, err := sqlextract.PlanExtractTable(summary, preflight.Doc.Size(), tableName, sqlextract.PlanOptions{})
	preflight.Release()
	if err != nil {
		return TransformResult{}, err
	}
	dst, err := sqlSaveDialog("Extract table to", safeFileName(tableName)+".sql")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	written, err := s.withFileJobResult(fileID, "Extract SQL table", jobKindTransform, func(ctx context.Context, progress func(int64, string)) (int64, error) {
		current, currentSummary, err := s.sqlSummaryForGeneration(fileID, generation)
		if err != nil {
			return 0, sqlAnalysisAfterDialogError(err)
		}
		defer current.Release()
		currentRange, err := sqlextract.PlanExtractTable(currentSummary, current.Doc.Size(), tableName, sqlextract.PlanOptions{})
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
		return exportRangesValidatedReader(ctx, current.Doc, verifiedSource, current.Path, dst, sqlextract.ByteRanges(currentRange), sqlextract.SlicePreamble(currentSummary), progress, func(validateCtx context.Context) error {
			return expected.validateContext(validateCtx, current.Doc, func(n, _ int64) { progress(0, "bytes written · rechecking source "+fmtByteCount(n)) })
		})
	})
	result := TransformResult{
		OutputPath:     dst,
		RecordsWritten: int64(len(sqlextract.ByteRanges(planned))),
		Note:           sqlextract.ResultNote(fmt.Sprintf("%s — analyzed regions only — %s", tableName, fmtByteCount(written)), summary),
	}
	if err != nil {
		return transformResultAfterPublication(result, err)
	}
	return result, nil
}

// SqlSplitByTableViaDialog writes one .sql file per table into a chosen folder.
func (s *FileService) SqlSplitByTableViaDialog(fileID string) (TransformResult, error) {
	preflight, summary, err := s.sqlSummaryFor(fileID)
	if err != nil {
		return TransformResult{}, err
	}
	generation := preflight.Generation
	preflight.Release()
	dir, err := sqlDirDialog("Choose a folder for the per-table files")
	if err != nil || strings.TrimSpace(dir) == "" {
		return TransformResult{}, err
	}
	sum, err := s.withFileJobResult(fileID, "Split SQL dump", jobKindTransform, func(ctx context.Context, progress func(int64, string)) (sqlextract.WriteSummary, error) {
		current, summary, err := s.sqlSummaryForGeneration(fileID, generation)
		if err != nil {
			return sqlextract.WriteSummary{}, sqlAnalysisAfterDialogError(err)
		}
		defer current.Release()
		expected, err := s.analyzedSQLSource(ctx, current, progress)
		if err != nil {
			return sqlextract.WriteSummary{}, err
		}
		verifiedSource, err := newVerifiedDocumentReader(ctx, expected, current.Doc)
		if err != nil {
			return sqlextract.WriteSummary{}, err
		}
		validateState := func(validateCtx context.Context) error {
			info, state, err := inspectDocumentSourceIdentity(current.Doc, current.Path, expected.info)
			if err != nil {
				return err
			}
			if !sameFileState(expected.info, info) || !expected.state.Equal(state) {
				return ErrOutputSourceChanged
			}
			return validateCtx.Err()
		}
		return sqlextract.SplitByTable(ctx, verifiedSource, current.Path, summary, sqlextract.WriteOptions{
			SeparateStatements: true,
			IncludeWarning:     true,
			ComputeSHA256:      true,
			OutputDir:          dir,
			Progress:           func(done int64, _ int64, _ int) { progress(done, "bytes written") },
			ValidateSource:     validateState,
			ValidateCompletion: func(validateCtx context.Context) error {
				return expected.validateContext(validateCtx, current.Doc, func(n, _ int64) { progress(0, "bytes written · rechecking source "+fmtByteCount(n)) })
			},
		})
	})
	if incomplete, ok := errors.AsType[*sqlextract.IncompleteWriteError](err); ok {
		sum = incomplete.Summary
	}
	result := TransformResult{
		OutputPath:     dir,
		RecordsWritten: int64(len(sum.Outputs)),
		Note:           sqlextract.ResultNote(fmt.Sprintf("%d tables · analyzed regions only · %s total", len(sum.Outputs), fmtByteCount(sum.BytesWritten)), summary),
	}
	if err == nil {
		return result, nil
	}
	if len(sum.Outputs) == 0 {
		return TransformResult{}, err
	}
	if sum.Complete {
		result.Note += "; completion manifest published with a finalization warning"
		return result, nil
	} else {
		result.Note += "; complete table outputs retained from an incomplete split"
		err = fmt.Errorf("split stopped after %d files in %q. Choose a new folder to retry: %w", len(sum.Outputs), dir, err)
	}
	return result, err
}

// SqlExtractSchemaViaDialog writes exact analyzed CREATE regions with no INSERT
// data. An empty tableName selects every discovered table.
func (s *FileService) SqlExtractSchemaViaDialog(fileID, tableName string) (TransformResult, error) {
	if err := validateSQLTableSelection(tableName, true); err != nil {
		return TransformResult{}, err
	}
	preflight, summary, err := s.sqlSummaryFor(fileID)
	if err != nil {
		return TransformResult{}, err
	}
	generation := preflight.Generation
	plannedRegions, defName, err := planSchemaExtraction(summary, preflight.Doc.Size(), tableName)
	preflight.Release()
	if err != nil {
		return TransformResult{}, err
	}
	dst, err := sqlSaveDialog("Save schema as", defName)
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	written, err := s.withFileJobResult(fileID, "Extract SQL schema", jobKindTransform, func(ctx context.Context, progress func(int64, string)) (int64, error) {
		current, currentSummary, err := s.sqlSummaryForGeneration(fileID, generation)
		if err != nil {
			return 0, sqlAnalysisAfterDialogError(err)
		}
		defer current.Release()
		regions, _, err := planSchemaExtraction(currentSummary, current.Doc.Size(), tableName)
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
		return exportRangesValidatedReader(ctx, current.Doc, verifiedSource, current.Path, dst, regions, sqlextract.SlicePreamble(currentSummary), progress, func(validateCtx context.Context) error {
			return expected.validateContext(validateCtx, current.Doc, func(n, _ int64) { progress(0, "bytes written · rechecking source "+fmtByteCount(n)) })
		})
	})
	result := TransformResult{OutputPath: dst, RecordsWritten: int64(len(plannedRegions)), Note: sqlextract.ResultNote("CREATE regions only — "+fmtByteCount(written), summary)}
	if err != nil {
		return transformResultAfterPublication(result, err)
	}
	return result, nil
}

// SqlExtractDataViaDialog writes exact analyzed INSERT/REPLACE regions for one
// table, with no DDL or surrounding dump SQL.
func (s *FileService) SqlExtractDataViaDialog(fileID, tableName string) (TransformResult, error) {
	if err := validateSQLTableSelection(tableName, false); err != nil {
		return TransformResult{}, err
	}
	preflight, summary, err := s.sqlSummaryFor(fileID)
	if err != nil {
		return TransformResult{}, err
	}
	generation := preflight.Generation
	plannedRegions, err := planDataExtraction(summary, preflight.Doc.Size(), tableName)
	preflight.Release()
	if err != nil {
		return TransformResult{}, err
	}
	dst, err := sqlSaveDialog("Save data as", safeFileName(tableName)+".data.sql")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	written, err := s.withFileJobResult(fileID, "Extract SQL data", jobKindTransform, func(ctx context.Context, progress func(int64, string)) (int64, error) {
		current, currentSummary, err := s.sqlSummaryForGeneration(fileID, generation)
		if err != nil {
			return 0, sqlAnalysisAfterDialogError(err)
		}
		defer current.Release()
		regions, err := planDataExtraction(currentSummary, current.Doc.Size(), tableName)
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
		return exportRangesValidatedReader(ctx, current.Doc, verifiedSource, current.Path, dst, regions, sqlextract.SlicePreamble(currentSummary), progress, func(validateCtx context.Context) error {
			return expected.validateContext(validateCtx, current.Doc, func(n, _ int64) { progress(0, "bytes written · rechecking source "+fmtByteCount(n)) })
		})
	})
	result := TransformResult{OutputPath: dst, RecordsWritten: int64(len(plannedRegions)), Note: sqlextract.ResultNote("INSERT/REPLACE regions only — "+fmtByteCount(written), summary)}
	if err != nil {
		return transformResultAfterPublication(result, err)
	}
	return result, nil
}

func findRange(ranges []sqlextract.TableRange, name string) (sqlextract.TableRange, bool) {
	for _, r := range ranges {
		if r.Name == name {
			return r, true
		}
	}
	return sqlextract.TableRange{}, false
}

// schemaRegion is a table's DDL byte range (CREATE … up to the first INSERT).
func schemaRegions(r sqlextract.TableRange) [][2]int64 {
	if len(r.Regions) > 0 {
		regions := make([][2]int64, 0, len(r.Regions))
		for _, region := range r.Regions {
			if region.Kind == sqlanalyze.RegionCreate {
				regions = append(regions, [2]int64{region.StartOffset, region.EndOffset})
			}
		}
		return regions
	}
	if r.CreateOffset < r.StartOffset || r.CreateOffset < 0 || r.CreateOffset >= r.EndOffset {
		return nil
	}
	start := r.CreateOffset
	end := r.EndOffset
	if r.InsertOffset > start && r.InsertOffset <= r.EndOffset {
		end = r.InsertOffset
	}
	if end <= start {
		return nil
	}
	return [][2]int64{{start, end}}
}

// dataRegion is a table's INSERT byte range (first INSERT to the next table).
func dataRegions(r sqlextract.TableRange) [][2]int64 {
	if len(r.Regions) > 0 {
		regions := make([][2]int64, 0, len(r.Regions))
		for _, region := range r.Regions {
			if region.Kind == sqlanalyze.RegionInsert || region.Kind == sqlanalyze.RegionReplace {
				regions = append(regions, [2]int64{region.StartOffset, region.EndOffset})
			}
		}
		return regions
	}
	if r.InsertOffset < r.StartOffset || r.InsertOffset < 0 || r.InsertOffset >= r.EndOffset {
		return nil
	}
	return [][2]int64{{r.InsertOffset, r.EndOffset}}
}

func planSchemaExtraction(summary sqlanalyze.Summary, sourceSize int64, tableName string) ([][2]int64, string, error) {
	ranges, err := sqlextract.PlanTableRanges(summary, sourceSize, sqlextract.PlanOptions{})
	if err != nil {
		return nil, "", err
	}
	regions := make([][2]int64, 0, len(ranges))
	defaultName := "schema.sql"
	if tableName == "" {
		schemaCount := 0
		for _, tableRange := range ranges {
			owned := schemaRegions(tableRange)
			regions = append(regions, owned...)
			schemaCount += len(owned)
		}
		if schemaCount == 0 {
			return nil, "", errors.New("no CREATE TABLE schema was discovered")
		}
		sort.SliceStable(regions, func(i, j int) bool { return regions[i][0] < regions[j][0] })
		return regions, defaultName, nil
	}
	tableRange, ok := findRange(ranges, tableName)
	if !ok {
		return nil, "", fmt.Errorf("table %q was not discovered", tableName)
	}
	owned := schemaRegions(tableRange)
	if len(owned) == 0 {
		return nil, "", fmt.Errorf("table %q has no CREATE TABLE schema", tableName)
	}
	return owned, safeFileName(tableName) + ".schema.sql", nil
}

func planDataExtraction(summary sqlanalyze.Summary, sourceSize int64, tableName string) ([][2]int64, error) {
	ranges, err := sqlextract.PlanTableRanges(summary, sourceSize, sqlextract.PlanOptions{})
	if err != nil {
		return nil, err
	}
	tableRange, ok := findRange(ranges, tableName)
	if !ok {
		return nil, fmt.Errorf("table %q was not discovered", tableName)
	}
	regions := dataRegions(tableRange)
	if len(regions) == 0 {
		return nil, fmt.Errorf("table %q has no INSERT or REPLACE data", tableName)
	}
	return regions, nil
}

func validateSQLTableSelection(tableName string, allowEmpty bool) error {
	if len(tableName) > sqlextract.MaxTableSelectionBytes {
		return sqlextract.ErrTableNameTooLong
	}
	if !allowEmpty && tableName == "" {
		return errors.New("table name is required")
	}
	return nil
}

func transformResultAfterPublication(result TransformResult, err error) (TransformResult, error) {
	if err == nil {
		return result, nil
	}
	if publication, ok := errors.AsType[*fileio.PublicationError](err); ok &&
		!publication.LocationUncertain &&
		publication.FinalPath == result.OutputPath {
		if result.Note != "" {
			result.Note += "; "
		}
		result.Note += "Output published with a finalization warning. Verify the file before using it."
		return result, nil
	}
	return TransformResult{}, err
}

// exportRanges streams the given byte ranges of doc, in order, into one file.
func exportRanges(ctx context.Context, doc *document.FileDocument, sourcePath, dst string, ranges [][2]int64, progress func(int64, string)) (int64, error) {
	return exportRangesValidated(ctx, doc, sourcePath, dst, ranges, progress, nil)
}

// exportRangesValidated stages all selected ranges and publishes them only
// after the caller confirms that the retained source still matches the exact
// source snapshot used to build the range plan.
func exportRangesValidated(ctx context.Context, doc *document.FileDocument, sourcePath, dst string, ranges [][2]int64, progress func(int64, string), validate func(context.Context) error) (int64, error) {
	return exportRangesValidatedReader(ctx, doc, doc, sourcePath, dst, ranges, sqlextract.SliceWarning, progress, validate)
}

func exportRangesValidatedReader(ctx context.Context, doc *document.FileDocument, source io.ReaderAt, sourcePath, dst string, ranges [][2]int64, preamble string, progress func(int64, string), validate func(context.Context) error) (int64, error) {
	if source == nil {
		return 0, errors.New("SQL export source is required")
	}
	return writeDataOutput(ctx, doc, sourcePath, dst, func(out io.Writer) error {
		bw := bufio.NewWriterSize(out, 1<<20)
		if _, err := bw.WriteString(preamble); err != nil {
			return err
		}
		var written int64
		for _, rg := range ranges {
			if err := ctx.Err(); err != nil {
				return err
			}
			if rg[1] <= rg[0] {
				continue
			}
			if written > 0 {
				if err := bw.WriteByte('\n'); err != nil {
					return err
				}
				written++
			}
			n, err := io.Copy(bw, &jobContextReader{ctx: ctx, reader: io.NewSectionReader(source, rg[0], rg[1]-rg[0]), completed: written, progress: progress, phase: "bytes written"})
			if err == nil && n != rg[1]-rg[0] {
				return io.ErrUnexpectedEOF
			}
			written += n
			if progress != nil {
				progress(written, "bytes written")
			}
			if err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return bw.Flush()
	}, validate)
}

type jobContextReader struct {
	ctx       context.Context
	reader    io.Reader
	completed int64
	progress  func(int64, string)
	phase     string
}

func (r *jobContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if r.progress != nil {
		previous := r.completed
		r.completed += int64(n)
		if previous>>22 != r.completed>>22 {
			r.progress(r.completed, r.phase)
		}
	}
	return n, err
}
