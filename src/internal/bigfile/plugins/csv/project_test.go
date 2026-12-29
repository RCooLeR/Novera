package csv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectColumnsReordersAndRemovesColumns(t *testing.T) {
	var out strings.Builder
	summary, err := ProjectColumns(context.Background(), strings.NewReader("id,name,city\n1,Ada,London\n2,Grace,NYC\n"), &out, ProjectOptions{
		Columns: []int{2, 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "city,id\nLondon,1\nNYC,2\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
	if summary.RecordsRead != 3 || summary.RecordsWritten != 3 {
		t.Fatalf("summary records = %d/%d, want 3/3", summary.RecordsRead, summary.RecordsWritten)
	}
	if summary.ColumnsWritten != 2 {
		t.Fatalf("columns written = %d, want 2", summary.ColumnsWritten)
	}
	if summary.Delimiter != ',' {
		t.Fatalf("delimiter = %q, want comma", summary.Delimiter)
	}
}

func TestProjectColumnsReusesShrinkingAndGrowingRows(t *testing.T) {
	var out strings.Builder
	_, err := ProjectColumns(t.Context(), strings.NewReader("a,b,c,d\nx,y\nz\n1,2,3\n"), &out, ProjectOptions{
		Columns: []int{2, 0, 1}, AllowShortRecords: true, MissingValue: "-",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "c,a,b\n-,x,y\n-,z,-\n3,1,2\n"; got != want {
		t.Fatalf("projection = %q, want %q", got, want)
	}
}

func TestProjectColumnsHandlesTSV(t *testing.T) {
	var out strings.Builder
	_, err := ProjectColumns(context.Background(), strings.NewReader("id\tname\tcity\n1\tAda\tLondon\n"), &out, ProjectOptions{
		Delimiter: '\t',
		Columns:   []int{1, 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "name\tcity\nAda\tLondon\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestProjectColumnsBufferedRowsPreserveLimitsAndShortFields(t *testing.T) {
	const input = "head,a,b,c\r\n1,\"x\r\n\"\"y\"\"\"\r\n2\r\n3,δ,tail\r\n"
	opts := ProjectOptions{Columns: []int{1, 0}, AllowShortRecords: true, MissingValue: "missing"}
	for _, step := range []int{1, 17, len(input)} {
		var out strings.Builder
		summary, err := ProjectColumns(t.Context(), &seamReader{data: []byte(input), step: step}, &out, opts)
		if err != nil || out.String() != "a,head\n\"x\n\"\"y\"\"\",1\nmissing,2\nδ,3\n" || summary.RecordsWritten != 4 {
			t.Fatalf("step %d: %q, %+v, %v", step, out.String(), summary, err)
		}
	}
	// The budget runs out between CR and LF after the closing quote.
	const first = "id,v\r\n"
	const last = "1,\"a\nb\"\r\n"
	opts.MaxRecordBytes = int64(len(last) - 1)
	var out strings.Builder
	_, err := ProjectColumns(t.Context(), strings.NewReader(first+last), &out, opts)
	var limit *RecordLimitError
	if !errors.As(err, &limit) || limit.Record != 2 || limit.StartOffset != int64(len(first)) || limit.ObservedBytes != int64(len(last)) {
		t.Fatalf("expected second-record byte limit, got %v", err)
	}
}

func TestProjectColumnsRejectsMissingColumnByDefault(t *testing.T) {
	var out strings.Builder
	_, err := ProjectColumns(context.Background(), strings.NewReader("id,name,city\n1,Ada\n"), &out, ProjectOptions{
		Columns: []int{0, 2},
	})
	if err == nil {
		t.Fatal("expected missing-column error")
	}
	if !strings.Contains(err.Error(), "record 2") || !strings.Contains(err.Error(), "column 2") {
		t.Fatalf("error = %q, want record and column context", err)
	}
}

func TestProjectColumnsCanFillMissingColumns(t *testing.T) {
	var out strings.Builder
	_, err := ProjectColumns(context.Background(), strings.NewReader("id,name,city\n1,Ada\n"), &out, ProjectOptions{
		Columns:           []int{0, 2},
		AllowShortRecords: true,
		MissingValue:      "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "id,city\n1,\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestPreviewProjectedColumnsReordersRowsWithoutWritingOutput(t *testing.T) {
	report, err := PreviewProjectedColumns(strings.NewReader("id,name,city\n1,Ada,London\n2,Grace,NYC\n"), ProjectPreviewOptions{
		Columns: []int{2, 0},
		MaxRows: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.RecordsRead != 2 || report.ColumnsWritten != 2 {
		t.Fatalf("report = %+v, want two records and two columns", report)
	}
	if got, want := FormatProjectPreviewReport(report), "Projected rows shown: 2"; !strings.Contains(got, want) {
		t.Fatalf("formatted report = %q, want substring %q", got, want)
	}
	formatted := FormatProjectPreviewReport(report)
	if !strings.Contains(formatted, "city,id") || !strings.Contains(formatted, "London,1") {
		t.Fatalf("formatted report = %q, want projected output sample", formatted)
	}
}

func TestPreviewProjectedColumnsHonorsBoundsAndMissingPolicy(t *testing.T) {
	report, err := PreviewProjectedColumns(strings.NewReader("id\tname\tcity\n1\tAda\n2\tGrace\tNYC\n"), ProjectPreviewOptions{
		Delimiter:         '\t',
		Columns:           []int{0, 2},
		AllowShortRecords: true,
		MissingValue:      "MISSING",
		MaxBytes:          14,
		MaxRows:           10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.TruncatedSample || report.BytesScanned != 14 {
		t.Fatalf("report = %+v, want bounded truncated sample", report)
	}
	formatted := FormatProjectPreviewReport(report)
	if !strings.Contains(formatted, "id\tcity") || !strings.Contains(formatted, "sample limited to 14 bytes") {
		t.Fatalf("formatted report = %q, want TSV sample and bound warning", formatted)
	}
}

func TestPreviewProjectedColumnsOmitsTrailingPartialRecord(t *testing.T) {
	report, err := PreviewProjectedColumns(strings.NewReader("id,name\n1,\"unterminated value"), ProjectPreviewOptions{
		Columns:  []int{0, 1},
		MaxBytes: 20,
		MaxRows:  10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Rows) != 1 || report.Rows[0][0] != "id" || report.Rows[0][1] != "name" {
		t.Fatalf("rows = %#v, want only complete header row", report.Rows)
	}
	formatted := FormatProjectPreviewReport(report)
	if !strings.Contains(formatted, "trailing partial record omitted") {
		t.Fatalf("formatted report = %q, want partial-record warning", formatted)
	}
}

func TestPreviewProjectedColumnsRejectsMissingColumnByDefault(t *testing.T) {
	_, err := PreviewProjectedColumns(strings.NewReader("id,name\n1,Ada\n"), ProjectPreviewOptions{
		Columns: []int{2},
	})
	if err == nil {
		t.Fatal("expected missing-column error")
	}
	if !strings.Contains(err.Error(), "record 1") || !strings.Contains(err.Error(), "column 2") {
		t.Fatalf("error = %q, want record and column context", err)
	}
}

func TestProjectColumnsRequiresColumns(t *testing.T) {
	var out strings.Builder
	if _, err := ProjectColumns(context.Background(), strings.NewReader("a,b\n"), &out, ProjectOptions{}); err == nil {
		t.Fatal("expected columns-required error")
	}
}

func TestProjectColumnsFileDeletesPartialOutputOnCancel(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.csv")
	output := filepath.Join(dir, "output.csv")
	if err := os.WriteFile(input, []byte("id,name\n1,Ada\n2,Grace\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	_, err := ProjectColumnsFile(ctx, input, output, ProjectOptions{
		Columns: []int{0},
		Progress: func(ProjectProgress) {
			cancel()
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(output); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial output still exists: %v", statErr)
	}
}

func TestProjectColumnsFileRejectsSamePath(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.csv")
	if err := os.WriteFile(input, []byte("id,name\n1,Ada\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectColumnsFile(context.Background(), input, input, ProjectOptions{Columns: []int{0}}); err == nil {
		t.Fatal("expected same-path error")
	}
}

func TestProjectColumnsFileRejectsExistingOutput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.csv")
	output := filepath.Join(dir, "output.csv")
	if err := os.WriteFile(input, []byte("id,name\n1,Ada\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("preexisting"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectColumnsFile(context.Background(), input, output, ProjectOptions{Columns: []int{0}}); err == nil {
		t.Fatal("expected existing-output error")
	}
	if data, err := os.ReadFile(output); err != nil || string(data) != "preexisting" {
		t.Fatalf("preexisting output changed, data=%q err=%v", data, err)
	}
}
