package csv

import (
	"context"
	stdcsv "encoding/csv"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGridRejectsQuoteSuffixBeforeItCanMergeRows(t *testing.T) {
	for _, input := range []string{
		"id,name,qty\n1,\"Foo\" Inc,5\n2,plain,6\n3,\"Bar\",7\n",
		"id,name,qty\r\n1,\"Foo\" Inc,5\r\n2,plain,6\r\n3,\"Bar\",7\r\n",
	} {
		for _, chunk := range []int{1, 7, len(input)} {
			r, err := NewGridReader(&csvChunkReader{data: []byte(input), chunk: chunk}, ',', 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Read(); err != nil {
				t.Fatal(err)
			}
			if row, err := r.Read(); !errors.Is(err, stdcsv.ErrQuote) || row != nil || !strings.Contains(err.Error(), "record 2") {
				t.Fatalf("chunk %d: merged malformed row = %v, error = %v", chunk, row, err)
			}
		}
	}
	// Retain the intentional grid tolerance for quotes in unquoted fields,
	// as well as valid escaped quotes and newlines in quoted fields.
	r, err := NewGridReader(strings.NewReader("id,note\n1,bare\"quote\n2,\"line\nwith \"\"quotes\"\"\"\n"), ',', 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"note", "bare\"quote", "line\nwith \"quotes\""} {
		row, err := r.Read()
		if err != nil || len(row) != 2 || row[1] != want {
			t.Fatalf("valid grid row = %v, error = %v, want %q", row, err, want)
		}
	}
}

type csvChunkReader struct {
	data  []byte
	chunk int
}

func (r *csvChunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data[:min(len(r.data), r.chunk)])
	r.data = r.data[n:]
	return n, nil
}

func TestGridRejectsBareCRSeparatorsAndPreservesQuotedCR(t *testing.T) {
	for _, input := range []string{"a,b\r1,2\r3,4\r", "a,b\r1,2\n", "a,b\n1,2\r"} {
		r, err := NewGridReader(strings.NewReader(input), ',', 0)
		if err != nil {
			t.Fatal(err)
		}
		for range 4 {
			_, err = r.Read()
			if err != nil {
				break
			}
		}
		if err == nil || !strings.Contains(err.Error(), "bare carriage return") {
			t.Fatalf("CR-only input error = %v", err)
		}
	}
	r, err := NewGridReader(strings.NewReader("a,b\r\n1,\"two\rthree\"\r\n"), ',', 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(); err != nil {
		t.Fatal(err)
	}
	row, err := r.Read()
	if err != nil || row[1] != "two\rthree" {
		t.Fatalf("quoted CR row=%v error=%v", row, err)
	}
}

func TestStrictCSVReadersIgnoreOnlyTrailingMultiColumnBlankLines(t *testing.T) {
	for _, ending := range []string{"\n", "\n\n\n", "\r\n\r\n"} {
		input := "id,name\n1,Ada\n" + ending
		r, err := NewTableReader(strings.NewReader(input), ',')
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := r.Read(); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.Read(); !errors.Is(err, io.EOF) {
			t.Fatalf("trailing lines error = %v", err)
		}
		if _, err := InferSchema(strings.NewReader(input), SchemaOptions{HasHeader: true}); err != nil {
			t.Fatal(err)
		}
		var output strings.Builder
		if _, err := ExportJSONL(t.Context(), strings.NewReader(input), &output, JSONLOptions{HasHeader: true}); err != nil || output.String() != "{\"id\":\"1\",\"name\":\"Ada\"}\n" {
			t.Fatalf("JSONL = %q error=%v", output.String(), err)
		}
		if _, err := FilterRows(t.Context(), strings.NewReader(input), io.Discard, FilterOptions{HasHeader: true, Op: "nonempty"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, input := range []string{"a,b\n1,2\n\n3,4\n", "a,b\n\r\n1,2\n", "a,b\n1,2\n\n \n"} {
		r, err := NewTableReader(strings.NewReader(input), ',')
		if err != nil {
			t.Fatal(err)
		}
		for range 5 {
			_, err = r.Read()
			if err != nil {
				break
			}
		}
		if err == nil || errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "blank before another record") {
			t.Fatalf("interior blank error = %v", err)
		}
	}
}

const malformedBareQuoteCSV = "id,name\n1,bad\"quote\n"

func TestCSVAnalysisAndProjectionPathsRejectMalformedQuotes(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		run  func(io.Reader) error
	}{
		{"schema", func(r io.Reader) error {
			_, err := InferSchemaContext(ctx, r, SchemaOptions{Delimiter: ',', HasHeader: true, MaxBytes: 1024, MaxRows: 10})
			return err
		}},
		{"profile", func(r io.Reader) error {
			_, err := ProfileColumns(ctx, r, SchemaOptions{Delimiter: ',', HasHeader: true, MaxBytes: 1024, MaxRows: 10})
			return err
		}},
		{"preview", func(r io.Reader) error {
			_, err := PreviewRowsContext(ctx, r, PreviewOptions{Delimiter: ',', HasHeader: true, MaxBytes: 1024, MaxRows: 10})
			return err
		}},
		{"project preview", func(r io.Reader) error {
			_, err := PreviewProjectedColumnsContext(ctx, r, ProjectPreviewOptions{Delimiter: ',', Columns: []int{0}, MaxBytes: 1024, MaxRows: 10})
			return err
		}},
		{"project", func(r io.Reader) error {
			_, err := ProjectColumns(ctx, r, io.Discard, ProjectOptions{Delimiter: ',', Columns: []int{0}})
			return err
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.run(strings.NewReader(malformedBareQuoteCSV)); err == nil {
				t.Fatal("malformed CSV was permissively accepted")
			}
		})
	}
}

func TestCSVFileTransformsRejectMalformedQuotesWithoutPublishing(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		run  func(string, string) error
	}{
		{"project", func(src, dst string) error {
			_, err := ProjectColumnsFile(ctx, src, dst, ProjectOptions{Delimiter: ',', Columns: []int{0}})
			return err
		}},
		{"filter", func(src, dst string) error {
			_, err := FilterRowsFile(ctx, src, dst, FilterOptions{Delimiter: ',', HasHeader: true, Column: 0, Op: "nonempty"})
			return err
		}},
		{"dedupe", func(src, dst string) error {
			_, err := DedupeRowsFile(ctx, src, dst, DedupeOptions{Delimiter: ',', HasHeader: true, KeyColumn: -1})
			return err
		}},
		{"sample", func(src, dst string) error {
			_, err := SampleRowsFile(ctx, src, dst, SampleOptions{Delimiter: ',', HasHeader: true, EveryN: 1})
			return err
		}},
		{"redact", func(src, dst string) error {
			_, err := RedactColumnsFile(ctx, src, dst, RedactOptions{Delimiter: ',', HasHeader: true, Columns: map[int]RedactMode{1: RedactFixed}})
			return err
		}},
		{"JSONL", func(src, dst string) error {
			_, err := ExportJSONLFile(ctx, src, dst, JSONLOptions{Delimiter: ',', HasHeader: true})
			return err
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "source.csv")
			dst := filepath.Join(dir, "output.dat")
			if err := os.WriteFile(src, []byte(malformedBareQuoteCSV), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := test.run(src, dst); err == nil {
				t.Fatal("malformed CSV was permissively accepted")
			}
			if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed transform published output: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "source.csv" {
				t.Fatalf("failed transform left artifacts: %v", entries)
			}
		})
	}
}
