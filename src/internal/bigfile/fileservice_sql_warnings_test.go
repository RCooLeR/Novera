package bigfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sqlanalyze "novera/internal/bigfile/plugins/sql/analyze"
)

func TestSQLExportReportsSeparateIdentitiesAndOmissions(t *testing.T) {
	const dump = "CREATE TABLE Users(id int);\nINSERT INTO users VALUES (1);\nINSERT INTO public.Users VALUES(2);\nALTER TABLE Users ADD PRIMARY KEY(id);\nTRUNCATE TABLE Users;"
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	meta, err := s.OpenFile(writeTempFile(t, "source.sql", []byte(dump)))
	if err != nil {
		t.Fatal(err)
	}
	summary, err := s.SqlAnalyze(meta.FileID)
	if err != nil || len(summary.Tables) != 3 {
		t.Fatalf("summary %+v, %v", summary, err)
	}
	lint, err := s.SqlLint(meta.FileID)
	if err != nil {
		t.Fatal(err)
	}
	var warnings string
	for _, finding := range lint.Findings {
		if finding.Severity == "warn" {
			warnings += finding.Title + " " + finding.Detail
		}
	}
	for _, part := range []string{"case", "Users", "users", "public", "ALTER", "TRUNCATE"} {
		if !strings.Contains(warnings, part) {
			t.Fatalf("missing %q in %q", part, warnings)
		}
	}
	dir := t.TempDir()
	oldDir := sqlDirDialog
	t.Cleanup(func() { sqlDirDialog = oldDir })
	sqlDirDialog = func(string) (string, error) { return dir, nil }
	split, err := s.SqlSplitByTableViaDialog(meta.FileID)
	if err != nil || split.RecordsWritten != 3 {
		t.Fatalf("split: %+v, %v", split, err)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "quarry-sql-extract-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"case", "unqualified", "ALTER", "TRUNCATE"} {
		if !strings.Contains(split.Note, part) || !strings.Contains(string(manifest), part) {
			t.Fatalf("split missing %q: %q %s", part, split.Note, manifest)
		}
	}
	var output string
	previous := sqlSaveDialog
	t.Cleanup(func() { sqlSaveDialog = previous })
	sqlSaveDialog = func(string, string) (string, error) { return output, nil }
	for _, op := range []struct {
		name string
		run  func() (TransformResult, error)
	}{
		{"table", func() (TransformResult, error) { return s.SqlExtractTableViaDialog(meta.FileID, "Users") }},
		{"schema", func() (TransformResult, error) { return s.SqlExtractSchemaViaDialog(meta.FileID, "Users") }},
		{"data", func() (TransformResult, error) { return s.SqlExtractDataViaDialog(meta.FileID, "users") }},
		{"fixture", func() (TransformResult, error) { return s.SqlSampleFixtureViaDialog(meta.FileID, 1) }},
	} {
		output = filepath.Join(t.TempDir(), op.name+".sql")
		result, err := op.run()
		if err != nil {
			t.Fatalf("%s: %v", op.name, err)
		}
		body, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{"case", "unqualified", "ALTER", "TRUNCATE"} {
			if !strings.Contains(result.Note, part) || !strings.Contains(string(body), part) {
				t.Fatalf("%s missing %q: %q %s", op.name, part, result.Note, body)
			}
		}
		if op.name == "table" && strings.Contains(string(body), "INSERT INTO") {
			t.Fatal("variant data was merged into exact table selection")
		}
		if op.name == "fixture" && !strings.Contains(string(body), "real source data") {
			t.Fatal("fixture missing data warning")
		}
	}
}

func TestSQLWhitespaceIdentifierIsNotAllSchemas(t *testing.T) {
	const source = "CREATE TABLE ` `(id int); CREATE TABLE t(id int);"
	summary, err := sqlanalyze.Analyze(t.Context(), strings.NewReader(source), sqlanalyze.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ranges, _, err := planSchemaExtraction(summary, int64(len(source)), " ")
	if err != nil || len(ranges) != 1 || source[ranges[0][0]:ranges[0][1]] != "CREATE TABLE ` `(id int);" {
		t.Fatalf("schema ranges %+v: %v", ranges, err)
	}
}

func TestSQLFixturePreservesReplaceAndEnforcesRowBudget(t *testing.T) {
	const dump = "-- MySQL dump 10.13\n/*!40101 SET NAMES utf8mb4 */;\nCREATE TABLE `users` (id int, label text);\nLOCK TABLES `users` WRITE;\nINSERT INTO `users` VALUES (1,'first');\nREPLACE LOW_PRIORITY INTO `users` (id, label) VALUES (2,'second; row'),(3,'third');\nUNLOCK TABLES;"
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	m, err := s.OpenFile(writeTempFile(t, "replace.sql", []byte(dump)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SqlAnalyze(m.FileID); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sample.sql")
	old := sqlSaveDialog
	t.Cleanup(func() { sqlSaveDialog = old })
	sqlSaveDialog = func(string, string) (string, error) { return path, nil }
	if _, err := s.SqlSampleFixtureViaDialog(m.FileID, 2); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = "INSERT INTO `users` VALUES (1,'first');\nREPLACE LOW_PRIORITY INTO `users` (id, label) VALUES (2,'second; row');\n"
	if !strings.HasSuffix(string(body), want) || !strings.Contains(string(body), "REPLACE can overwrite") || strings.Contains(string(body), "third") {
		t.Fatalf("fixture: %s", body)
	}
}

func TestSQLFixtureRejectsUnsupportedReplaceWithoutPublishing(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := filepath.Join(t.TempDir(), "out.sql")
	old := sqlSaveDialog
	t.Cleanup(func() { sqlSaveDialog = old })
	sqlSaveDialog = func(string, string) (string, error) { return path, nil }
	for _, statement := range []string{"REPLACE INTO t SELECT id FROM s;", "REPLACE INTO t VALUES (1),(LAST_INSERT_ID());", "INSERT INTO t VALUES (1),(2) ON CONFLICT DO NOTHING;"} {
		m, err := s.OpenFile(writeTempFile(t, "source.sql", []byte("CREATE TABLE t(id int);\n"+statement)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SqlAnalyze(m.FileID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SqlSampleFixtureViaDialog(m.FileID, 1); err == nil || !strings.Contains(err.Error(), "sample table") {
			t.Fatalf("%s accepted or unexpected failure: %v", statement, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unsafe fixture published: %v", err)
		}
	}
}
