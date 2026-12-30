package csv

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestJSONLAndMySQLPreserveEmbeddedCRLFAcrossReadSeams(t *testing.T) {
	for _, value := range []string{"one\r\ntwo", "one\r\r\ntwo", "one\rtwo\nthree\r\nfour", "\"quoted\"\r\n"} {
		row := "1,\"" + strings.ReplaceAll(value, "\"", "\"\"") + "\"\r\n"
		input := "id,note\r\n" + row
		for _, chunk := range []int{1, 2, 7, len(input)} {
			newInput := func() io.Reader { return &csvChunkReader{data: []byte(input), chunk: chunk} }
			var output strings.Builder
			if _, err := ExportJSONL(t.Context(), newInput(), &output, JSONLOptions{HasHeader: true}); err != nil {
				t.Fatal(err)
			}
			var object map[string]string
			if err := json.Unmarshal([]byte(output.String()), &object); err != nil || object["note"] != value {
				t.Fatalf("chunk %d JSONL value=%q want=%q error=%v", chunk, object["note"], value, err)
			}
			output.Reset()
			if _, err := ConvertToSQL(t.Context(), newInput(), &output, SQLConvertOptions{TableName: "t", HasHeader: true}); err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf("CONVERT(X'%X' USING utf8mb4)", []byte(value))
			if !strings.Contains(output.String(), want) {
				t.Fatalf("chunk %d SQL lost original CRLF: %q", chunk, output.String())
			}
			reader, err := newBoundedCSVReader(t.Context(), newInput(), csvReaderConfig{Delimiter: ',', StrictLines: true, PreserveQuotedCRLF: true, MaxRecordBytes: int64(len(row))})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := reader.Read(); err != nil {
				t.Fatal(err)
			}
			got, err := reader.Read()
			if err != nil || got[1] != value || reader.InputOffset() != int64(len(input)) {
				t.Fatalf("chunk %d: row=%q offset=%d error=%v", chunk, got, reader.InputOffset(), err)
			}
			limited, err := newBoundedCSVReader(t.Context(), strings.NewReader(row), csvReaderConfig{Delimiter: ',', StrictLines: true, PreserveQuotedCRLF: true, MaxRecordBytes: int64(len(row) - 1)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := limited.Read(); !errors.Is(err, ErrCSVRecordTooLarge) {
				t.Fatalf("raw record bound not retained: %v", err)
			}
		}
	}
}

func TestSQLSourceSelectionPreservesNamesAndEveryDataRow(t *testing.T) {
	for _, tc := range []struct {
		input         string
		header        bool
		sources       []int
		names, values string
	}{
		{"a,b\n1,2\n3,4\n", true, []int{1, 0}, "(`b`, `a`)", "('2', '1'),\n  ('4', '3')"},
		{"a,b\n1,2\n3,4\n", true, []int{1}, "(`b`)", "('2'),\n  ('4')"},
		{"1,2\n3,4\n", false, []int{1, 0}, "(`column_2`, `column_1`)", "('2', '1'),\n  ('4', '3')"},
	} {
		var output strings.Builder
		summary, err := ConvertToSQL(t.Context(), strings.NewReader(tc.input), &output, SQLConvertOptions{TableName: "t", HasHeader: tc.header, TextByDefault: true, SourceColumns: tc.sources})
		if err != nil || summary.RowsWritten != 2 || !strings.Contains(output.String(), tc.names) || !strings.Contains(output.String(), tc.values) {
			t.Fatalf("selection output=%q summary=%+v error=%v", output.String(), summary, err)
		}
	}
}

func TestBooleanErrorDoesNotExposeCellData(t *testing.T) {
	_, err := mysqlBooleanLiteral(strings.Repeat("synthetic-cell-content", 10000))
	if err == nil || len(err.Error()) > 160 || strings.Contains(err.Error(), "synthetic-cell-content") {
		t.Fatal("BOOLEAN error exposed cell data or was unbounded")
	}
}

func TestProjectDefaultPreservesSingleColumnBlankRecord(t *testing.T) {
	var output strings.Builder
	summary, err := ProjectColumns(t.Context(), strings.NewReader("a\n\nb\n"), &output, ProjectOptions{Columns: []int{0}})
	if err != nil || summary.RecordsWritten != 3 || output.String() != "a\n\"\"\nb\n" {
		t.Fatalf("projection output=%q summary=%+v error=%v", output.String(), summary, err)
	}
}

func TestProfileMarksDistinctCountsApproximateForTruncatedSample(t *testing.T) {
	report, err := ProfileColumns(t.Context(), strings.NewReader("id\n1\n2\n3\n"), SchemaOptions{HasHeader: true, MaxRows: 2})
	if err != nil || !report.TruncatedSample || len(report.Columns) != 1 || !report.Columns[0].DistinctCapped {
		t.Fatalf("partial profile=%+v error=%v", report, err)
	}
}

func TestSchemaPreservesLeadingZeroDecimalIdentifiers(t *testing.T) {
	for _, value := range []string{"007.50", "-004.2", "00.5"} {
		if got := classifySchemaValue(value); got != schemaText {
			t.Fatalf("leading-zero identifier %q classified as %v", value, got)
		}
	}
	if got := classifySchemaValue("0.50"); got != schemaFloat {
		t.Fatalf("ordinary decimal classified as %v", got)
	}
}
