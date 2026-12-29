package csv

import (
	"bytes"
	stdcsv "encoding/csv"
	"io"
	"strings"
	"testing"
)

func TestCSVProjectionRejectsExtraFieldsInBothReaders(t *testing.T) {
	input := "id,name\n1,Ada\n2,Lin,private\n"
	for _, step := range []int{1, len(input)} {
		r := &seamReader{data: []byte(input), step: step}
		summary, err := ProjectColumns(t.Context(), r, io.Discard, ProjectOptions{Columns: []int{1}, StrictLines: true})
		if err == nil || !strings.Contains(err.Error(), "record 3") || summary.RecordsWritten != 2 {
			t.Fatalf("step %d: %+v, %v", step, summary, err)
		}
	}
	if _, err := PreviewProjectedColumns(strings.NewReader(input), ProjectPreviewOptions{Columns: []int{1}}); err == nil {
		t.Fatal("preview accepted wider record")
	}
	if _, err := AddColumn(t.Context(), strings.NewReader(input), io.Discard, AddColumnOptions{Delimiter: ',', Position: 2, CheckAppendWidth: true}); err == nil {
		t.Fatal("appended a new field in the middle of a wide row")
	}
}

func TestCSVSingleEmptyCellsRoundTripAndMasking(t *testing.T) {
	var out bytes.Buffer
	summary, err := ProjectColumns(t.Context(), strings.NewReader("\ufeffid\tvalue\r\n1\t\r\n2\tkeep\r\n3\t\n"), &out, ProjectOptions{
		Delimiter: '\t', Columns: []int{1}, StrictLines: true,
	})
	if err != nil || summary.RecordsWritten != 4 || out.String() != "value\n\"\"\nkeep\n\"\"\n" {
		t.Fatalf("single-column projection: %q, %+v, %v", out.String(), summary, err)
	}
	out.Reset()
	masked, err := RedactColumns(t.Context(), strings.NewReader("first@example.net\r\n\r\nsecond@example.net\n"), &out, RedactOptions{
		Delimiter: ',', HasHeader: false, Columns: map[int]RedactMode{0: RedactNull},
	})
	if err != nil || masked.RecordsRead != 3 || masked.RecordsWritten != 3 || masked.CellsMasked != 2 {
		t.Fatalf("headerless mask: %+v, %v", masked, err)
	}
	rows, err := stdcsv.NewReader(&out).ReadAll()
	if err != nil || len(rows) != 3 || rows[0][0] != "" || rows[1][0] != "" || rows[2][0] != "" {
		t.Fatalf("masked round trip: %#v, %v", rows, err)
	}
	out.Reset()
	_, err = RedactColumns(t.Context(), strings.NewReader("name,email\rA,a@example.net\rB,b@example.net\r"), &out, RedactOptions{
		Delimiter: ',', HasHeader: true, Columns: map[int]RedactMode{1: RedactNull},
	})
	if err == nil || out.Len() != 0 {
		t.Fatal("CR-only file leaked unmasked records")
	}
	out.Reset()
	masked, err = RedactColumns(t.Context(), strings.NewReader("\n\nsecret\n"), &out, RedactOptions{Delimiter: ',', Columns: map[int]RedactMode{0: RedactNull}})
	if err != nil || masked.RecordsWritten != 3 || out.String() != strings.Repeat("\"\"\n", 3) {
		t.Fatalf("initial empty rows: %+v, %v", masked, err)
	}
}

func TestCSVMarkdownQuotesHeaderAndCellContent(t *testing.T) {
	text := MarkdownPreview([]string{"field\nname|id"}, [][]string{{"<tag>[link](url)\nnext"}})
	if strings.Count(text, "\n") != 3 || !strings.Contains(text, "name\\|id") || strings.Contains(text, "<tag>") || strings.Contains(text, "[link]") {
		t.Fatalf("broken markdown: %q", text)
	}
}

func TestCSVNumericFilterExactAndStrict(t *testing.T) {
	var out bytes.Buffer
	opts := FilterOptions{HasHeader: true, Column: 0, Op: "gt", Value: "9007199254740992"}
	got, err := FilterRows(t.Context(), strings.NewReader("id\n9007199254740992\n9007199254740993\n9007199254740992.01\n"), &out, opts)
	if err != nil || got.RecordsWritten != 3 || out.String() != "id\n9007199254740993\n9007199254740992.01\n" {
		t.Fatalf("decimal filter: %+v %q %v", got, out.String(), err)
	}
	for _, value := range []string{"NaN", "unknown", "Inf", "1e3", ""} {
		if _, err := FilterRows(t.Context(), strings.NewReader("id\n"+value+"\n"), io.Discard, opts); err == nil {
			t.Errorf("accepted invalid numeric cell %q", value)
		}
	}
	opts.Column = 1
	if _, err := FilterRows(t.Context(), strings.NewReader("id\n"), io.Discard, opts); err == nil {
		t.Fatal("accepted nonexistent filter column")
	}
}

func TestCSVMySQLTextPreservesLateIdentifiersAndHeaderlessRows(t *testing.T) {
	input := "id\n" + strings.Repeat("7\n", 210) + "0012\n+555\n123456789012345678901\n"
	opts := SQLConvertOptions{TableName: "items", TextByDefault: true, HasHeader: true, IncludeCreateTable: true}
	rep, err := PreviewSQLConversion(strings.NewReader(input), SQLPreviewOptions{SQLConvertOptions: opts, MaxRows: 2})
	if err != nil || !strings.Contains(rep.SQL, "LONGTEXT") || !strings.Contains(rep.SQL, "utf8mb4") {
		t.Fatalf("preview: %q, %v", rep.SQL, err)
	}
	var out bytes.Buffer
	summary, err := ConvertToSQLReaderAt(t.Context(), strings.NewReader(input), int64(len(input)), &out, opts)
	if err != nil || summary.RowsWritten != 213 || !strings.Contains(out.String(), "'0012'") || !strings.Contains(out.String(), "'123456789012345678901'") || !strings.HasPrefix(out.String(), "SET NAMES utf8mb4;") {
		t.Fatalf("text output: %+v, %v", summary, err)
	}
	opts.ColumnTypes = []string{SQLTypeBigInt}
	if _, err := ConvertToSQL(t.Context(), strings.NewReader(input), io.Discard, opts); err == nil {
		t.Fatal("explicit BIGINT accepted a leading-zero ID")
	}
	out.Reset()
	opts.HasHeader, opts.IncludeCreateTable, opts.ColumnTypes = false, false, nil
	first, err := ConvertToSQL(t.Context(), strings.NewReader("001,first\n002,second\n"), &out, opts)
	if err != nil || first.RowsWritten != 2 || !strings.Contains(out.String(), "'001', 'first'") {
		t.Fatalf("headerless: %q, %v", out.String(), err)
	}
}

func TestCSVDelimitedDetectionAndProfileSample(t *testing.T) {
	for input, delimiter := range map[string]rune{"id\t\tname\n1\t\ta\n2\t\tb\n": '\t', "id;price\n1;1,25\n2;4,90\n": ';'} {
		got, err := InspectReader(strings.NewReader(input), InspectOptions{})
		if err != nil || got.Delimiter != delimiter || delimiter == '\t' && got.Columns != 3 {
			t.Fatalf("detection: %+v, %v", got, err)
		}
	}
	input := "number,id\n10,0001\n2,0002\n3,0003\n"
	got, err := ProfileColumns(t.Context(), strings.NewReader(input), SchemaOptions{HasHeader: true, MaxRows: 3})
	if err != nil || !got.TruncatedSample || got.Columns[0].Min != "2" || got.Columns[0].Max != "10" || got.Columns[1].SQLType != SQLTypeText {
		t.Fatalf("profile: %+v, %v", got, err)
	}
}

func TestCSVWindows1252StrictWindow(t *testing.T) {
	opts := DecodeWindowOptions{Encoding: "Windows-1252", AtBOF: true, MaxRawBytes: 12, MaxDecodedBytes: 36, TrackOffsets: true}
	sample, err := DecodeSourceWindow(t.Context(), strings.NewReader("caf\xe9,\x80"), opts)
	if err != nil || string(sample.Data) != "café,€" || sample.RuneRawEnds[5] != 6 {
		t.Fatalf("%+v %v", sample, err)
	}
	if _, err := DecodeSourceWindow(t.Context(), strings.NewReader("\x81"), opts); err == nil {
		t.Fatal("accepted undefined codepage byte")
	}
}

func TestCSVLongMySQLHeaderRetainsDistinctColumns(t *testing.T) {
	prefix := strings.Repeat("é", 64)
	input := prefix + "A," + prefix + "B\n1,2\n"
	var out bytes.Buffer
	_, err := ConvertToSQL(t.Context(), strings.NewReader(input), &out, SQLConvertOptions{TableName: "items", TextByDefault: true, HasHeader: true})
	if err != nil || !strings.Contains(out.String(), prefix) || !strings.Contains(out.String(), strings.Repeat("é", 62)+"_2") {
		t.Fatalf("long names %q %v", out.String(), err)
	}
}

func TestCSVJSONLOrderedDuplicateHeaders(t *testing.T) {
	var out bytes.Buffer
	input := "z,a,z,z_2\n1,2,3,4\n"
	_, err := ExportJSONL(t.Context(), strings.NewReader(input), &out, JSONLOptions{HasHeader: true, UniqueKeys: true, NumberKeys: true})
	if err != nil || out.String() != "{\"z\":1,\"a\":2,\"z_2\":3,\"z_2_2\":4}\n" {
		t.Fatalf("%s %v", out.String(), err)
	}
}

func TestCSVInspectionKeepsValidRowsBeforeMalformedQuote(t *testing.T) {
	input := "id\tlabel\n1\tx\n2\ty\n3\t5\" pipe\n"
	got, err := InspectReader(strings.NewReader(input), InspectOptions{SourceTruncated: true})
	if err != nil || got.Delimiter != '\t' || got.RecordsScanned != 3 || got.Confidence != "low" {
		t.Fatalf("%+v, %v", got, err)
	}
}
