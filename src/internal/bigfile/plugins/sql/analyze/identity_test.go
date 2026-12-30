package analyze

import (
	"errors"
	"strings"
	"testing"
)

func TestSQLIdentityWarningsUseComponents(t *testing.T) {
	summary := Summary{Tables: []Table{
		{Name: "one.records", Database: "one", TableName: "records"},
		{Name: "two.records", Database: "two", TableName: "records"},
		{Name: "one.records.literal", TableName: "one.records"},
	}}
	if err := summary.checkIdentities(t.Context()); err != nil || summary.CaseVariants[0] != "" || summary.QualifierVariants[0] != "" {
		t.Fatalf("different schemas or literal dot conflated: %+v, %v", summary, err)
	}
	summary.Tables = append(summary.Tables, Table{Name: "ONE.Records", Database: "ONE", TableName: "Records"}, Table{Name: "records", TableName: "records"})
	if err := summary.checkIdentities(t.Context()); err != nil || summary.CaseVariants[1] != "ONE.Records" || summary.QualifierVariants[1] != "records" {
		t.Fatalf("variants missing: %+v, %v", summary, err)
	}
}

func TestSQLIdentityCollisionRefusesAmbiguousSelection(t *testing.T) {
	const sql = "CREATE TABLE `db`.`t` (i int); INSERT INTO ```db``.``t``` VALUES(1);"
	_, err := Analyze(t.Context(), strings.NewReader(sql), Options{})
	if !errors.Is(err, ErrAmbiguousStatement) {
		t.Fatalf("ambiguous display: %v", err)
	}
}

func TestSQLOmittedChangesOnlyStandalone(t *testing.T) {
	const source = "INSERT INTO t VALUES (1,'DELETE') ON DUPLICATE KEY UPDATE x=2; -- TRUNCATE\n CREATE UNIQUE INDEX idx ON t(x);"
	for _, chunk := range []int{1, 16, DefaultChunkBytes} {
		summary, err := Analyze(t.Context(), strings.NewReader(source), Options{ChunkSize: chunk})
		if err != nil || summary.OtherDML != 0 || !summary.ExternalDDL {
			t.Fatalf("chunk %d: %+v %v", chunk, summary, err)
		}
		summary, err = Analyze(t.Context(), strings.NewReader(source+" UPDATE t SET x=3;DELETE FROM t; TRUNCATE TABLE t;"), Options{ChunkSize: chunk})
		if err != nil || summary.OtherDML.String() != "UPDATE, DELETE, TRUNCATE" {
			t.Fatalf("chunk %d: %+v %v", chunk, summary, err)
		}
	}
}
