package bigfile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strings"

	sqlanalyze "novera/internal/bigfile/plugins/sql/analyze"
	sqlextract "novera/internal/bigfile/plugins/sql/extract"
	"novera/internal/bigfile/session"
	"novera/internal/bigfile/units"
)

var (
	ErrSQLCleanupPresetsDisabled     = errors.New("SQL cleanup presets are disabled until token-aware transformations preserve structured SQL and serialized values")
	ErrSQLRegexReplaceUnsupported    = errors.New("regex SQL replacement is unavailable for serialization-aware replacement; use plain find/replace so PHP/WordPress byte lengths can be recalculated")
	ErrSQLReplaceEncodingUnsupported = errors.New("serialization-aware SQL replacement currently requires a non-binary UTF-8 SQL dump")
	ErrSQLAnalysisRequired           = errors.New("analyze the dump first")
	ErrSQLAnalysisStale              = errors.New("SQL analysis is stale; analyze the current dump again")
	ErrSQLSchemaDiffBudget           = errors.New("SQL schema diff exceeds its bounded input or retained-memory budget")

	errStagedDataSource = errors.New("staged edits differ from the source on disk; open the saved copy to use data tools on your edits")

	sqlSaveDialog = saveDialog
	sqlDirDialog  = dirDialog
)

func sqlAnalysisAfterDialogError(err error) error {
	if errors.Is(err, ErrSQLAnalysisRequired) {
		return errors.Join(ErrSQLAnalysisStale, err)
	}
	return err
}

// SqlTable is one discovered table in a dump.
type SqlTable struct {
	Name         string `json:"name"`
	CreateOffset int64  `json:"createOffset"`
	InsertOffset int64  `json:"insertOffset"`
	Bytes        int64  `json:"bytes"` // approx byte size of the table's region in the dump
}

// SqlSummaryResult is the result of analysing a SQL dump.
type SqlSummaryResult struct {
	Tables       []SqlTable `json:"tables"`
	CreateTables int        `json:"createTables"`
	InsertTables int        `json:"insertTables"`
	DefinerCount int        `json:"definerCount"`
	Header       bool       `json:"header"`
}

type cachedSQLSummary struct {
	Generation uint64
	Summary    sqlanalyze.Summary
	Digest     [sha256.Size]byte
	Verified   bool
	LastUsed   uint64
}

const maxCachedSQLSummaries = 4

func (s *FileService) invalidateSQLSummary(fileID string) {
	s.sqlMu.Lock()
	delete(s.sqlSummary, fileID)
	s.sqlMu.Unlock()
}

func (s *FileService) invalidateSQLSummaryGeneration(fileID string, generation uint64) {
	s.sqlMu.Lock()
	if cached, ok := s.sqlSummary[fileID]; ok && cached.Generation == generation {
		delete(s.sqlSummary, fileID)
	}
	s.sqlMu.Unlock()
}

func (s *FileService) evictSQLSummariesLocked(keepFileID string) {
	for len(s.sqlSummary) > maxCachedSQLSummaries {
		oldestID := ""
		var oldestUse uint64
		for fileID, cached := range s.sqlSummary {
			if fileID == keepFileID {
				continue
			}
			if oldestID == "" || cached.LastUsed < oldestUse {
				oldestID = fileID
				oldestUse = cached.LastUsed
			}
		}
		if oldestID == "" {
			return
		}
		delete(s.sqlSummary, oldestID)
	}
}

// SqlAnalyze streams a single pass over the dump to discover tables and stats,
// caching the result for later extraction. This is a full pass — the UI should
// show progress for huge files.
func (s *FileService) SqlAnalyze(fileID string) (SqlSummaryResult, error) {
	// Register the cancellable job before acquiring a document lease. Close and
	// refresh therefore never wait behind an analysis that is invisible to the
	// job manager.
	return s.withFileJobResult(fileID, "Analyze SQL dump", jobKindSQLAnalysis, func(ctx context.Context, progress func(int64, string)) (SqlSummaryResult, error) {
		f, ok := s.reg.Get(fileID)
		if !ok {
			return SqlSummaryResult{}, fmt.Errorf("unknown file id %q", fileID)
		}
		defer f.Release()
		fail := func(err error) (SqlSummaryResult, error) {
			s.invalidateSQLSummaryGeneration(fileID, f.Generation)
			if errors.Is(err, ErrOutputSourceChanged) {
				err = errors.Join(ErrSQLAnalysisStale, err)
			}
			return SqlSummaryResult{}, err
		}

		if err := validateSQLSource(f); err != nil {
			return fail(err)
		}
		expected, err := captureDocumentSourceExpectation(ctx, f.Doc, f.Path, func(done, _ int64) {
			progress(done, "bytes verified")
		})
		if err != nil {
			return fail(err)
		}
		verifiedSource, err := newVerifiedDocumentReader(ctx, expected, f.Doc)
		if err != nil {
			return fail(err)
		}
		// Count bytes across all passes so the monotonic job counter keeps moving.
		summary, err := sqlanalyze.Analyze(ctx, verifiedSource, sqlanalyze.Options{
			Progress: func(p sqlanalyze.Progress) { progress(expected.size+p.BytesProcessed, "total processed · analyzing") },
		})
		if err != nil {
			return fail(err)
		}
		if err := expected.validateContext(ctx, f.Doc, func(done, _ int64) {
			progress(2*expected.size+done, "total processed · reverifying")
		}); err != nil {
			return fail(err)
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}

		// Per-table byte size is the sum of exact owned statement regions.
		sizeByName := map[string]int64{}
		if ranges, planErr := sqlextract.PlanTableRanges(summary, f.Doc.Size(), sqlextract.PlanOptions{}); planErr == nil {
			for _, tableRange := range ranges {
				sizeByName[tableRange.Name] = tableRange.Bytes
			}
		}
		tables := make([]SqlTable, 0, len(summary.Tables))
		for _, table := range summary.Tables {
			tables = append(tables, SqlTable{
				Name:         table.Name,
				CreateOffset: table.CreateOffset,
				InsertOffset: table.InsertOffset,
				Bytes:        sizeByName[table.Name],
			})
		}
		result := SqlSummaryResult{
			Tables:       tables,
			CreateTables: summary.CreateTables,
			InsertTables: summary.InsertTables,
			DefinerCount: summary.DefinerCount,
			Header:       summary.MysqldumpHeader,
		}
		if err := publishServiceJobOutput(ctx, func() (bool, error) {
			s.sqlMu.Lock()
			s.sqlUseSeq++
			s.sqlSummary[fileID] = cachedSQLSummary{
				Generation: f.Generation,
				Summary:    summary,
				Digest:     expected.digest,
				Verified:   true,
				LastUsed:   s.sqlUseSeq,
			}
			s.evictSQLSummariesLocked(fileID)
			s.sqlMu.Unlock()
			return true, nil
		}); err != nil {
			return fail(err)
		}
		return result, nil
	})
}

// SqlLintFinding is one issue found in a dump.
type SqlLintFinding struct {
	Severity string `json:"severity"` // info | warn
	Title    string `json:"title"`
	Detail   string `json:"detail"`
}

// SqlLintResult is the dump-linter output (derived from the cached analysis).
type SqlLintResult struct {
	Findings []SqlLintFinding `json:"findings"`
}

// SqlLint reports dump issues from the cached analysis: empty tables, DEFINER
// usage, mixed charsets/collations, and the largest tables. No new file scan.
func (s *FileService) SqlLint(fileID string) (SqlLintResult, error) {
	f, summary, err := s.sqlSummaryFor(fileID)
	if err != nil {
		return SqlLintResult{}, err
	}
	defer f.Release()
	var out []SqlLintFinding
	if pair := summary.CaseVariants; pair[0] != "" {
		out = append(out, SqlLintFinding{Severity: "warn", Title: "Table names differ only by case", Detail: fmt.Sprintf("%q and %q are exported separately. Check your server's case rules before importing.", pair[0], pair[1])})
	}
	if pair := summary.QualifierVariants; pair[0] != "" {
		out = append(out, SqlLintFinding{Severity: "warn", Title: "Qualified and unqualified table names overlap", Detail: fmt.Sprintf("%q and %q are exported separately. Check the default schema before importing.", pair[0], pair[1])})
	}
	if summary.ExternalDDL {
		out = append(out, SqlLintFinding{Severity: "warn", Title: "Separate schema changes omitted", Detail: "The dump contains ALTER or CREATE INDEX statements. Check keys, indexes, constraints and AUTO_INCREMENT settings in the source."})
	}
	if changes := summary.OtherDML.String(); changes != "" {
		out = append(out, SqlLintFinding{Severity: "warn", Title: "Data changes omitted", Detail: "Exports skip standalone " + changes + " statements. Exported rows may differ from the final database."})
	}

	empty := make([]string, 0)
	for _, t := range summary.Tables {
		if t.CreateOffset >= 0 && t.InsertOffset < 0 {
			empty = append(empty, t.Name)
		}
	}
	if len(empty) > 0 {
		out = append(out, SqlLintFinding{Severity: "info", Title: fmt.Sprintf("%d tables with no analyzed INSERT or REPLACE", len(empty)), Detail: previewList(empty)})
	}
	if summary.DefinerCount > 0 {
		out = append(out, SqlLintFinding{Severity: "warn", Title: fmt.Sprintf("%d DEFINER clauses", summary.DefinerCount), Detail: "Re-import may fail unless the definer user exists; review these clauses with a token-aware SQL tool."})
	}
	if len(summary.Charsets) > 1 {
		out = append(out, SqlLintFinding{Severity: "warn", Title: "mixed charsets", Detail: mapKeys(summary.Charsets)})
	}
	if len(summary.Collations) > 1 {
		out = append(out, SqlLintFinding{Severity: "info", Title: "mixed collations", Detail: mapKeys(summary.Collations)})
	}
	if ranges, perr := sqlextract.PlanTableRanges(summary, f.Doc.Size(), sqlextract.PlanOptions{}); perr == nil {
		largest := append([]sqlextract.TableRange(nil), ranges...)
		sort.Slice(largest, func(i, j int) bool { return largest[i].Bytes > largest[j].Bytes })
		parts := make([]string, 0, 3)
		for i := 0; i < len(largest) && i < 3; i++ {
			parts = append(parts, fmt.Sprintf("%s (%s)", largest[i].Name, fmtByteCount(largest[i].Bytes)))
		}
		if len(parts) > 0 {
			out = append(out, SqlLintFinding{Severity: "info", Title: "largest tables", Detail: strings.Join(parts, ", ")})
		}
	}
	if len(out) == 0 {
		out = append(out, SqlLintFinding{Severity: "info", Title: "no issues found", Detail: ""})
	}
	return SqlLintResult{Findings: out}, nil
}

func previewList(names []string) string {
	if len(names) > 8 {
		return strings.Join(names[:8], ", ") + fmt.Sprintf(", … (+%d)", len(names)-8)
	}
	return strings.Join(names, ", ")
}

func mapKeys(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

// sqlSummaryFor returns the file and its cached analysis, or an error to analyze first.
func (s *FileService) sqlSummaryFor(fileID string) (*session.File, sqlanalyze.Summary, error) {
	f, ok := s.reg.Get(fileID)
	if !ok {
		return nil, sqlanalyze.Summary{}, fmt.Errorf("unknown file id %q", fileID)
	}
	s.sqlMu.Lock()
	cached, have := s.sqlSummary[fileID]
	if have && cached.Generation == f.Generation {
		s.sqlUseSeq++
		cached.LastUsed = s.sqlUseSeq
		s.sqlSummary[fileID] = cached
	}
	s.sqlMu.Unlock()
	if !have || cached.Generation != f.Generation {
		f.Release()
		return nil, sqlanalyze.Summary{}, ErrSQLAnalysisRequired
	}
	if err := validateSQLSource(f); err != nil {
		f.Release()
		return nil, sqlanalyze.Summary{}, err
	}
	if err := f.Doc.ValidateUnchanged(); err != nil {
		generation := f.Generation
		f.Release()
		s.invalidateSQLSummaryGeneration(fileID, generation)
		return nil, sqlanalyze.Summary{}, errors.Join(ErrSQLAnalysisStale, err)
	}
	return f, cached.Summary, nil
}

// sqlSummaryForGeneration reacquires both the retained document and analysis
// snapshot after a native dialog. A refreshed document is reported as a source
// change even though RefreshFile also invalidates its cached SQL summary.
func (s *FileService) sqlSummaryForGeneration(fileID string, generation uint64) (*session.File, sqlanalyze.Summary, error) {
	f, ok := s.reg.Get(fileID)
	if !ok {
		return nil, sqlanalyze.Summary{}, fmt.Errorf("unknown file id %q", fileID)
	}
	if f.Generation != generation {
		f.Release()
		return nil, sqlanalyze.Summary{}, errors.Join(ErrSQLAnalysisStale, ErrOutputSourceChanged)
	}
	s.sqlMu.Lock()
	cached, have := s.sqlSummary[fileID]
	if have && cached.Generation == generation {
		s.sqlUseSeq++
		cached.LastUsed = s.sqlUseSeq
		s.sqlSummary[fileID] = cached
	}
	s.sqlMu.Unlock()
	if !have || cached.Generation != generation {
		f.Release()
		return nil, sqlanalyze.Summary{}, ErrSQLAnalysisRequired
	}
	if err := validateSQLSource(f); err != nil {
		f.Release()
		return nil, sqlanalyze.Summary{}, err
	}
	if err := f.Doc.ValidateUnchanged(); err != nil {
		f.Release()
		s.invalidateSQLSummaryGeneration(fileID, generation)
		return nil, sqlanalyze.Summary{}, errors.Join(ErrSQLAnalysisStale, err)
	}
	return f, cached.Summary, nil
}

func baseName(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// SqlListPresets exposes no names while structural cleanup presets remain
// fail-closed.
func (s *FileService) SqlListPresets() []string {
	return []string{}
}

// SqlApplyPresetViaDialog is retained for generated-binding compatibility. It
// rejects before file lookup, dialogs, jobs, or filesystem work.
func (s *FileService) SqlApplyPresetViaDialog(fileID, name, a1, a2, a3, a4 string) (TransformResult, error) {
	return TransformResult{}, ErrSQLCleanupPresetsDisabled
}

func safeFileName(name string) string {
	return sqlextract.SafeFilenameComponent(name)
}

func fmtByteCount(n int64) string {
	return units.FormatBytes(n)
}

func validateSQLSource(file *session.File) error {
	if file.HasStagedEdits() {
		return errStagedDataSource
	}
	meta := file.Doc.Metadata()
	if meta.EncodingOverride != "" {
		return errViewerEncodingOverride
	}
	if meta.Binary || !strings.EqualFold(meta.Encoding, "UTF-8") {
		return errors.New("SQL tools require a UTF-8 text dump")
	}
	return nil
}

// The same session and timestamps can outlive an external rewrite. Check the
// content digest used to produce the offsets before reading any selected span.
func (s *FileService) analyzedSQLSource(ctx context.Context, file *session.File, progress func(int64, string)) (*documentSourceExpectation, error) {
	expected, err := captureDocumentSourceExpectation(ctx, file.Doc, file.Path, func(n, _ int64) { progress(0, "verifying source · "+fmtByteCount(n)) })
	if err != nil {
		return nil, err
	}
	s.sqlMu.Lock()
	cached := s.sqlSummary[file.ID]
	s.sqlMu.Unlock()
	if !cached.Verified || cached.Generation != file.Generation || cached.Digest != expected.digest {
		return nil, errors.Join(ErrSQLAnalysisStale, ErrOutputSourceChanged)
	}
	return expected, nil
}
