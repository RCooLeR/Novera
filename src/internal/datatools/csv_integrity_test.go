package datatools

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestCSVWorkspaceStrictHeadersAndWidths(t *testing.T) {
	input := "\ufeffid, name \r\n001,\r\n002,Ada\r\n"
	schema, err := InferCSVSchema(strings.NewReader(input), ',', 2)
	if err != nil || schema.Truncated || schema.Columns[0].Name != "id" || schema.Columns[0].Type != "TEXT" {
		t.Fatalf("schema: %+v, %v", schema, err)
	}
	var out bytes.Buffer
	count, err := ProjectCSV(strings.NewReader(input), &out, ',', []string{"name"})
	if err != nil || count != 2 || out.String() != "name\n\"\"\nAda\n" {
		t.Fatalf("projection: %q %v", out.String(), err)
	}
	for _, source := range []string{"id,id\n1,2\n", "id,name\n1,Ada,extra\n", "id,name\n1\n", "id,name\n1,mal\"formed\n", "\xff\xfei\x00d\x00"} {
		if _, err := ProjectCSV(strings.NewReader(source), io.Discard, ',', []string{"id"}); err == nil {
			t.Errorf("accepted malformed or ambiguous source %q", source)
		}
	}
	if _, err := ProjectCSV(strings.NewReader(input), io.Discard, ',', []string{"id", " id "}); err == nil {
		t.Fatal("accepted duplicate column selection")
	}
}

func TestCSVWorkspaceConversionPreservesEmptyTextAndRejectsRaggedRows(t *testing.T) {
	opts := SQLConvertOptions{Columns: []string{"id", "code"}, IncludeCreate: true, ColumnTypes: []string{"LONGTEXT", "LONGTEXT"}}
	sql, err := PreviewCSVToSQL(strings.NewReader("id,code\n1,\n2,001\n"), opts, 10)
	if err != nil || !strings.Contains(sql, "'1', ''") || !strings.Contains(sql, "'001'") || !strings.Contains(sql, "utf8mb4") {
		t.Fatalf("preview: %q, %v", sql, err)
	}
	if _, err := ConvertCSVToSQL(strings.NewReader("id,code\n1,01,extra\n"), io.Discard, opts); err == nil {
		t.Fatal("conversion omitted an extra field")
	}
}

func TestCSVWorkspaceSQLPreviewBudgetAndNames(t *testing.T) {
	opts := SQLConvertOptions{TableName: "orders", Columns: []string{"id"}}
	if text, err := PreviewCSVToSQL(strings.NewReader("id\n"+strings.Repeat("a", 2<<20)+"\n"), opts, 50); err == nil || text != "" {
		t.Fatal("unbounded SQL preview")
	}
	for _, table := range []string{strings.Repeat("a", 65), "x\ny", "x\x00y"} {
		opts.TableName = table
		if _, err := ConvertCSVToSQL(strings.NewReader("id\n1\n"), io.Discard, opts); err == nil {
			t.Errorf("accepted invalid table name %q", table)
		}
	}
}

func TestCSVWorkspaceRejectsUnclosedQuotedFields(t *testing.T) {
	const data = "id,name\n1,\"unfinished\n2,next\n"
	if _, err := InferCSVSchema(strings.NewReader(data), ',', 10); err == nil {
		t.Fatal("schema accepted an incomplete row")
	}
	if _, err := ProjectCSV(strings.NewReader(data), io.Discard, ',', []string{"id"}); err == nil {
		t.Fatal("projection omitted malformed data")
	}
	if _, err := AddCSVColumn(strings.NewReader(data), io.Discard, ',', "extra", "x"); err == nil {
		t.Fatal("column addition accepted an incomplete row")
	}
	opts := SQLConvertOptions{TableName: "people", Columns: []string{"id", "name"}}
	if _, err := ConvertCSVToSQL(strings.NewReader(data), io.Discard, opts); err == nil {
		t.Fatal("conversion accepted an incomplete row")
	}
}
