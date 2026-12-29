package bigfile

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"

	sqlanalyze "novera/internal/bigfile/plugins/sql/analyze"
	sqlschemadiff "novera/internal/bigfile/plugins/sql/schemadiff"
	"novera/internal/bigfile/session"
)

var sqlSchemaDiffReadHook struct {
	sync.RWMutex
	fn func(context.Context, string, int64, int64) error
}

var sqlSchemaDiffLeaseHook struct {
	sync.RWMutex
	fn func(string)
}

func notifySQLSchemaDiffRead(ctx context.Context, fileID string, start, end int64) error {
	sqlSchemaDiffReadHook.RLock()
	hook := sqlSchemaDiffReadHook.fn
	sqlSchemaDiffReadHook.RUnlock()
	if hook == nil {
		return nil
	}
	return hook(ctx, fileID, start, end)
}

func installSQLSchemaDiffReadHook(hook func(context.Context, string, int64, int64) error) func() {
	sqlSchemaDiffReadHook.Lock()
	previous := sqlSchemaDiffReadHook.fn
	sqlSchemaDiffReadHook.fn = hook
	sqlSchemaDiffReadHook.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			sqlSchemaDiffReadHook.Lock()
			sqlSchemaDiffReadHook.fn = previous
			sqlSchemaDiffReadHook.Unlock()
		})
	}
}

func notifySQLSchemaDiffLease(fileID string) {
	sqlSchemaDiffLeaseHook.RLock()
	hook := sqlSchemaDiffLeaseHook.fn
	sqlSchemaDiffLeaseHook.RUnlock()
	if hook != nil {
		hook(fileID)
	}
}

func installSQLSchemaDiffLeaseHook(hook func(string)) func() {
	sqlSchemaDiffLeaseHook.Lock()
	previous := sqlSchemaDiffLeaseHook.fn
	sqlSchemaDiffLeaseHook.fn = hook
	sqlSchemaDiffLeaseHook.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			sqlSchemaDiffLeaseHook.Lock()
			sqlSchemaDiffLeaseHook.fn = previous
			sqlSchemaDiffLeaseHook.Unlock()
		})
	}
}

// SqlSchemaDiffResult is the structural diff between two dumps.
type SqlSchemaDiffResult struct {
	FileA          string                    `json:"fileA"`
	FileB          string                    `json:"fileB"`
	AddedTables    []string                  `json:"addedTables"`
	RemovedTables  []string                  `json:"removedTables"`
	ChangedTables  []sqlschemadiff.TableDiff `json:"changedTables"`
	UnchangedCount int                       `json:"unchangedCount"`
}

// SqlSchemaDiff compares complete bounded CREATE TABLE structure for two
// analyzed dumps (A = baseline, B = new), including constraints, indexes,
// options, qualified identity, and column order.
func (s *FileService) SqlSchemaDiff(fileIDA, fileIDB string) (SqlSchemaDiffResult, error) {
	return s.runServiceJob(jobSpec{
		Title:   "Compare SQL schemas",
		Kind:    "sql-schema-diff",
		FileID:  fileIDA,
		FileIDs: []string{fileIDA, fileIDB},
	}, func(ctx context.Context, progress func(int64, int64, string)) (SqlSchemaDiffResult, error) {
		if fileIDA == fileIDB {
			lease, err := s.acquireSQLSchemaLease(fileIDA)
			if err != nil {
				return SqlSchemaDiffResult{}, err
			}
			defer lease.file.Release()
			return s.sqlSchemaDiffFromLeases(ctx, &lease, &lease, true, progress)
		}

		firstID, secondID := fileIDA, fileIDB
		if secondID < firstID {
			firstID, secondID = secondID, firstID
		}
		first, err := s.acquireSQLSchemaLease(firstID)
		if err != nil {
			return SqlSchemaDiffResult{}, err
		}
		defer first.file.Release()
		second, err := s.acquireSQLSchemaLease(secondID)
		if err != nil {
			return SqlSchemaDiffResult{}, err
		}
		defer second.file.Release()

		baseline, current := &first, &second
		if fileIDA != firstID {
			baseline, current = &second, &first
		}
		return s.sqlSchemaDiffFromLeases(ctx, baseline, current, false, progress)
	})
}

type sqlSchemaLease struct {
	file           *session.File
	summary        sqlanalyze.Summary
	analysisDigest [sha256.Size]byte
	plan           sqlSchemaReadPlan
	expected       *documentSourceExpectation
	verified       *verifiedDocumentReader
}

func (s *FileService) acquireSQLSchemaLease(fileID string) (sqlSchemaLease, error) {
	f, summary, err := s.sqlSummaryFor(fileID)
	if err != nil {
		return sqlSchemaLease{}, err
	}
	s.sqlMu.Lock()
	cached, ok := s.sqlSummary[fileID]
	s.sqlMu.Unlock()
	if !ok || cached.Generation != f.Generation || !cached.Verified {
		f.Release()
		return sqlSchemaLease{}, errors.Join(ErrSQLAnalysisStale, ErrSQLAnalysisRequired)
	}
	notifySQLSchemaDiffLease(fileID)
	return sqlSchemaLease{
		file:           f,
		summary:        summary,
		analysisDigest: cached.Digest,
	}, nil
}

func (s *FileService) sqlSchemaDiffFromLeases(
	ctx context.Context,
	baseline *sqlSchemaLease,
	current *sqlSchemaLease,
	sameFile bool,
	progress func(int64, int64, string),
) (SqlSchemaDiffResult, error) {
	if baseline == nil || current == nil || baseline.file == nil || current.file == nil {
		return SqlSchemaDiffResult{}, errors.New("SQL schema diff requires two retained analysis leases")
	}
	if baseline.summary.ExternalDDL || current.summary.ExternalDDL {
		return SqlSchemaDiffResult{}, errors.New("schema comparison requires complete CREATE TABLE definitions. Separate ALTER or CREATE INDEX statements may change the keys")
	}
	planA, err := planSQLSchemaReads(ctx, baseline.summary, baseline.file.Doc.Size())
	if err != nil {
		return SqlSchemaDiffResult{}, err
	}
	baseline.plan = planA
	plans := []sqlSchemaReadPlan{planA}
	if sameFile {
		current.plan = planA
	} else {
		planB, err := planSQLSchemaReads(ctx, current.summary, current.file.Doc.Size())
		if err != nil {
			return SqlSchemaDiffResult{}, err
		}
		current.plan = planB
		plans = append(plans, planB)
	}
	budget, err := newSQLSchemaDiffBudget(plans...)
	if err != nil {
		return SqlSchemaDiffResult{}, err
	}

	sourceBytes := baseline.file.Doc.Size()
	if !sameFile {
		if current.file.Doc.Size() > maxJobProgressValue-sourceBytes {
			sourceBytes = maxJobProgressValue
		} else {
			sourceBytes += current.file.Doc.Size()
		}
	}
	totalWork := sqlSchemaDiffWorkTotal(sourceBytes, budget.totalInput)
	completed := int64(0)
	report := func(value int64, note string) {
		if progress != nil {
			progress(value, totalWork, note)
		}
	}

	if err := s.captureSQLSchemaLease(ctx, baseline, completed, totalWork, "verifying baseline source", progress); err != nil {
		return SqlSchemaDiffResult{}, err
	}
	completed += baseline.file.Doc.Size()
	if sameFile {
		current.expected = baseline.expected
		current.verified = baseline.verified
	} else {
		if err := s.captureSQLSchemaLease(ctx, current, completed, totalWork, "verifying comparison source", progress); err != nil {
			return SqlSchemaDiffResult{}, err
		}
		completed += current.file.Doc.Size()
	}

	parseBase := completed
	ta, err := s.parsedSchemaFromLease(ctx, baseline, budget, func(used int64, note string) {
		report(parseBase+used, note)
	})
	if err != nil {
		return SqlSchemaDiffResult{}, err
	}
	var tb []sqlschemadiff.Table
	if sameFile {
		tb = ta
	} else {
		tb, err = s.parsedSchemaFromLease(ctx, current, budget, func(used int64, note string) {
			report(parseBase+used, note)
		})
		if err != nil {
			return SqlSchemaDiffResult{}, err
		}
	}
	completed = parseBase + budget.totalInput

	diff, err := sqlschemadiff.DiffContext(ctx, ta, tb)
	if err != nil {
		return SqlSchemaDiffResult{}, err
	}
	if err := s.revalidateSQLSchemaLease(ctx, baseline, completed, totalWork, "revalidating baseline source", progress); err != nil {
		return SqlSchemaDiffResult{}, err
	}
	completed += baseline.file.Doc.Size()
	if !sameFile {
		if err := s.revalidateSQLSchemaLease(ctx, current, completed, totalWork, "revalidating comparison source", progress); err != nil {
			return SqlSchemaDiffResult{}, err
		}
		completed += current.file.Doc.Size()
	}
	if !s.reg.IsCurrentGeneration(baseline.file.ID, baseline.file.Generation) ||
		(!sameFile && !s.reg.IsCurrentGeneration(current.file.ID, current.file.Generation)) {
		s.invalidateSQLSummaryGeneration(baseline.file.ID, baseline.file.Generation)
		if !sameFile {
			s.invalidateSQLSummaryGeneration(current.file.ID, current.file.Generation)
		}
		return SqlSchemaDiffResult{}, errors.Join(ErrSQLAnalysisStale, ErrOutputSourceChanged)
	}

	result := SqlSchemaDiffResult{
		FileA:          baseName(baseline.file.Path),
		FileB:          baseName(current.file.Path),
		AddedTables:    diff.AddedTables,
		RemovedTables:  diff.RemovedTables,
		ChangedTables:  diff.ChangedTables,
		UnchangedCount: diff.UnchangedCount,
	}
	if err := commitSQLSchemaDiff(ctx, s, baseline, current, sameFile); err != nil {
		return SqlSchemaDiffResult{}, err
	}
	report(completed, "schemas compared")
	return result, nil
}

func sqlSchemaDiffWorkTotal(sourceBytes, inputBytes int64) int64 {
	if sourceBytes < 0 || inputBytes < 0 || sourceBytes > (maxJobProgressValue-inputBytes)/2 {
		return maxJobProgressValue
	}
	return sourceBytes*2 + inputBytes
}

func (s *FileService) captureSQLSchemaLease(
	ctx context.Context,
	lease *sqlSchemaLease,
	completed int64,
	total int64,
	note string,
	progress func(int64, int64, string),
) error {
	expected, err := captureDocumentSourceExpectation(ctx, lease.file.Doc, lease.file.Path, func(done, _ int64) {
		if progress != nil {
			progress(completed+done, total, note)
		}
	})
	if err != nil {
		return s.sqlSchemaSourceError(lease, err)
	}
	if expected.digest != lease.analysisDigest {
		return s.sqlSchemaSourceError(lease, ErrOutputSourceChanged)
	}
	verified, err := newVerifiedDocumentReader(ctx, expected, lease.file.Doc)
	if err != nil {
		return s.sqlSchemaSourceError(lease, err)
	}
	lease.expected = expected
	lease.verified = verified
	return nil
}

func (s *FileService) revalidateSQLSchemaLease(
	ctx context.Context,
	lease *sqlSchemaLease,
	completed int64,
	total int64,
	note string,
	progress func(int64, int64, string),
) error {
	err := lease.expected.validateContext(ctx, lease.file.Doc, func(done, _ int64) {
		if progress != nil {
			progress(completed+done, total, note)
		}
	})
	return s.sqlSchemaSourceError(lease, err)
}

func (s *FileService) sqlSchemaSourceError(lease *sqlSchemaLease, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrOutputSourceChanged) {
		if lease != nil && lease.file != nil {
			s.invalidateSQLSummaryGeneration(lease.file.ID, lease.file.Generation)
		}
		return errors.Join(ErrSQLAnalysisStale, err)
	}
	return err
}

func commitSQLSchemaDiff(
	ctx context.Context,
	service *FileService,
	baseline *sqlSchemaLease,
	current *sqlSchemaLease,
	sameFile bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	jobID, ok := serviceJobID(ctx)
	if !ok {
		return nil
	}
	generationsCurrent := true
	if !service.jobs().commit(jobID, func() bool {
		generationsCurrent = ctx.Err() == nil &&
			baseline != nil &&
			baseline.file != nil &&
			service.reg.IsCurrentGeneration(baseline.file.ID, baseline.file.Generation) &&
			(sameFile ||
				(current != nil &&
					current.file != nil &&
					service.reg.IsCurrentGeneration(current.file.ID, current.file.Generation)))
		return generationsCurrent
	}) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !generationsCurrent {
			service.invalidateSQLSummaryGeneration(baseline.file.ID, baseline.file.Generation)
			if !sameFile && current != nil && current.file != nil {
				service.invalidateSQLSummaryGeneration(current.file.ID, current.file.Generation)
			}
			return errors.Join(ErrSQLAnalysisStale, ErrOutputSourceChanged)
		}
		return ErrJobCancelled
	}
	return ctx.Err()
}
