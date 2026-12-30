package bigfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"novera/internal/bigfile/fileio"
)

func TestSQLFixtureExcludesSessionAndDestructivePreamble(t *testing.T) {
	service := NewFileService()
	source := writeTempFile(t, "fixture.sql", []byte("BEGIN TRANSACTION;\nDROP TABLE IF EXISTS t;\nCREATE TABLE t(id int);\nINSERT INTO t VALUES (1),(2);\nCOMMIT;"))
	meta, err := service.OpenFile(source)
	if err != nil {
		t.Fatal(err)
	}
	defer service.CloseFile(meta.FileID)
	if _, err := service.SqlAnalyze(meta.FileID); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "sample.sql")
	previous := sqlSaveDialog
	sqlSaveDialog = func(string, string) (string, error) { return dst, nil }
	t.Cleanup(func() { sqlSaveDialog = previous })
	if _, err := service.SqlSampleFixtureViaDialog(meta.FileID, 1); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !strings.HasPrefix(string(got), "-- Partial SQL export") || !strings.Contains(string(got), "CREATE TABLE t(id int);\nINSERT") || !strings.Contains(string(got), "(1)") || strings.Contains(string(got), "(2)") {
		t.Fatalf("fixture %q, %v", got, err)
	}
}

func TestSQLExportChecksAnalysisDigest(t *testing.T) {
	service := NewFileService()
	source := writeTempFile(t, "a.sql", []byte("CREATE TABLE t(id int);"))
	meta, err := service.OpenFile(source)
	if err != nil {
		t.Fatal(err)
	}
	defer service.CloseFile(meta.FileID)
	if _, err := service.SqlAnalyze(meta.FileID); err != nil {
		t.Fatal(err)
	}
	cached := service.sqlSummary[meta.FileID]
	cached.Digest[0] ^= 1
	service.sqlSummary[meta.FileID] = cached
	dst := filepath.Join(t.TempDir(), "out.sql")
	previous := sqlSaveDialog
	sqlSaveDialog = func(string, string) (string, error) { return dst, nil }
	t.Cleanup(func() { sqlSaveDialog = previous })
	if _, err := service.SqlExtractTableViaDialog(meta.FileID, "t"); !errors.Is(err, ErrSQLAnalysisStale) {
		t.Fatalf("accepted stale analysis: %v", err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published stale SQL")
	}
}

func TestSQLTransformTextValidation(t *testing.T) {
	for _, s := range []string{"-- comment\rINSERT INTO t VALUES (1);", "x\x00y", "ok\n\xff", "end\r"} {
		if _, err := io.ReadAll(sqlTextReader(strings.NewReader(s))); err == nil {
			t.Errorf("accepted invalid SQL text %q", s)
		}
	}
	input := "SELECT 'café';\r\n"
	var out strings.Builder
	if _, err := io.CopyBuffer(&out, sqlTextReader(strings.NewReader(input)), make([]byte, 1)); err != nil || out.String() != input {
		t.Fatalf("valid input %q, %v", out.String(), err)
	}
}

func TestDataToolsRefuseBothStagedAndSavedRevisions(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"test.sql", "CREATE TABLE t (id int);\n"},
		{"test.csv", "id,name\n1,Ada\n"},
	} {
		s := NewFileService()
		t.Cleanup(func() { _ = s.ServiceShutdown() })
		meta, err := s.OpenFile(writeTempFile(t, tc.name, []byte(tc.text)))
		if err != nil {
			t.Fatal(err)
		}
		id := meta.FileID
		prepareEditSessionForTest(t, s, id)
		if _, err := s.StageEdit(id, 0, 1, "X", editRevisionForTest(s, id)); err != nil {
			t.Fatal(err)
		}
		for _, saved := range []bool{false, true} {
			if saved {
				if _, err := s.saveCopy(id, filepath.Join(t.TempDir(), tc.name)); err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasSuffix(tc.name, ".csv") {
				_, err = s.CsvInspect(id)
			} else {
				_, err = s.SqlAnalyze(id)
			}
			if !errors.Is(err, errStagedDataSource) {
				t.Errorf("%s, saved copy %v: %v", tc.name, saved, err)
			}
		}
	}
}

func TestDataToolsCSVProgressKeepsUnits(t *testing.T) {
	var done int64
	var label string
	report := csvJobProgress(func(n int64, note string) { done = n; label = note })
	report(123456, "verifying source")
	if done != 0 {
		t.Fatal("source hash became row count")
	}
	report(3, "rows read")
	report(123456, "revalidating source")
	if done != 3 || !strings.Contains(label, "rows read") {
		t.Fatalf("reported %d %s", done, label)
	}
}

func TestSQLDataExportWarning(t *testing.T) {
	failure := errors.New("dialog unavailable")
	result, err := transformResultAfterPublication(TransformResult{OutputPath: "saved.sql"}, &fileio.PublicationError{FinalPath: "saved.sql", Err: failure})
	if err != nil || result.OutputPath != "saved.sql" || !strings.Contains(result.Note, "warning") {
		t.Fatalf("%+v %v", result, err)
	}
	if _, err := transformResultAfterPublication(TransformResult{OutputPath: "saved.sql"}, &fileio.PublicationError{FinalPath: "saved.sql", LocationUncertain: true, Err: failure}); err == nil {
		t.Fatal("uncertain publication treated as successful")
	}
}

func TestDataJobProgressCoalescesAndRetainsFinalCount(t *testing.T) {
	manager := &jobManager{}
	count := 0
	var final int64
	manager.emit = func(name string, data any) {
		if name == "bigfile:job-progress" {
			count++
		}
		if name == "bigfile:job-end" {
			final = data.(map[string]any)["completed"].(int64)
		}
	}
	job, err := manager.begin(jobSpec{})
	if err != nil {
		t.Fatal(err)
	}
	for n := int64(1); n <= 1000; n++ {
		manager.report(job.id, n, 0, "bytes written")
	}
	manager.finish(job, "done")
	if count >= 100 || final != 1000 {
		t.Fatalf("%d events, final count %d", count, final)
	}
}
