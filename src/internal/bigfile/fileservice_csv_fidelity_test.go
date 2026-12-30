package bigfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCSVProfileScansBoundedDataRowsAndSharesSchemaNullPolicy(t *testing.T) {
	var input strings.Builder
	input.WriteString("id,age\n")
	for row := 1; row <= 500; row++ {
		age := "30"
		if row == 400 {
			age = ""
		}
		fmt.Fprintf(&input, "%d,%s\n", row, age)
	}
	path := filepath.Join(t.TempDir(), "profile.csv")
	if err := os.WriteFile(path, []byte(input.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	meta, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := s.CsvProfile(meta.FileID, "comma", true)
	if err != nil || profile.RecordsScanned != 500 || profile.Truncated || len(profile.Columns) != 2 || profile.Columns[1].Null != 1 || profile.Columns[1].SQLType != "BIGINT" {
		t.Fatalf("profile=%+v error=%v", profile, err)
	}
	schema, err := s.CsvSchema(meta.FileID, "comma", true)
	if err != nil || len(schema.Columns) != 2 || schema.Columns[1].Null != 1 || schema.Columns[1].SQLType != "BIGINT" {
		t.Fatalf("schema=%+v error=%v", schema, err)
	}
}

func TestCSVTransformReceiptsCountDataRowsWithoutHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "counts.csv")
	if err := os.WriteFile(path, []byte("id,city\n1,Lviv\n2,Kyiv\n3,Lviv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	meta, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	generation := csvServiceGeneration(t, s, meta.FileID)
	for _, tc := range []struct {
		name    string
		written int64
		run     func() (TransformResult, error)
	}{
		{"filter", 2, func() (TransformResult, error) {
			return s.CsvFilterViaDialog(meta.FileID, generation, ",", true, 1, "eq", "Lviv", false)
		}},
		{"dedupe", 2, func() (TransformResult, error) { return s.CsvDedupeViaDialog(meta.FileID, generation, ",", true, 1) }},
		{"sample", 3, func() (TransformResult, error) { return s.CsvSampleViaDialog(meta.FileID, generation, ",", true, 1) }},
		{"redact", 3, func() (TransformResult, error) {
			return s.CsvRedactViaDialog(meta.FileID, generation, ",", true, []CsvRedactColumn{{Index: 1, Mode: "fixed"}}, "masked")
		}},
		{"JSONL", 3, func() (TransformResult, error) {
			return s.CsvExportJSONLViaDialog(meta.FileID, generation, ",", true, false)
		}},
		{"MySQL", 3, func() (TransformResult, error) {
			return s.CsvToSQLViaDialog(meta.FileID, generation, ",", "t", true, false)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			destination := filepath.Join(t.TempDir(), "output")
			installNonSQLCSVSaveDialog(t, func(string, string) (string, error) { return destination, nil })
			result, err := tc.run()
			if err != nil || result.RecordsRead != 3 || result.RecordsWritten != tc.written {
				t.Fatalf("%s receipt=%+v error=%v", tc.name, result, err)
			}
		})
	}
}

func TestCSVFilterReceiptHandlesHeaderOnlyZeroMatchesAndHeaderlessInput(t *testing.T) {
	for _, tc := range []struct {
		name, input   string
		header        bool
		read, written int64
	}{
		{"header only", "id,city\n", true, 0, 0},
		{"zero matches", "id,city\n1,Kyiv\n", true, 1, 0},
		{"headerless", "1,Lviv\n2,Kyiv\n", false, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "source.csv")
			if err := os.WriteFile(path, []byte(tc.input), 0o600); err != nil {
				t.Fatal(err)
			}
			s := NewFileService()
			t.Cleanup(func() { _ = s.ServiceShutdown() })
			meta, err := s.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			installNonSQLCSVSaveDialog(t, func(string, string) (string, error) { return filepath.Join(filepath.Dir(path), "output.csv"), nil })
			result, err := s.CsvFilterViaDialog(meta.FileID, csvServiceGeneration(t, s, meta.FileID), ",", tc.header, 1, "eq", "Lviv", false)
			if err != nil || result.RecordsRead != tc.read || result.RecordsWritten != tc.written {
				t.Fatalf("receipt=%+v error=%v", result, err)
			}
		})
	}
}
