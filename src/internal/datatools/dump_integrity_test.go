package datatools

import (
	"io"
	"strings"
	"testing"
)

func TestDumpStatementOwnershipAndCSVFidelity(t *testing.T) {
	source := "\ufeffCREATE TABLE public.\"User\" (\n id int, -- user's id; \n name text);\n" +
		"INSERT INTO log VALUES ('unrelated\nINSERT INTO public.\"User\" VALUES (99);');" +
		"INSERT INTO public.\"User\" (id, name) VALUES (1, ' Ada '),(2,NULL);INSERT INTO public.\"User\" (id, name) VALUES (3,'');\n" +
		"INSERT INTO public.user VALUES (4,'else');"
	analysis, err := AnalyzeSQLDump(strings.NewReader(source), 0)
	if err != nil || len(analysis.Tables) != 3 || analysis.InsertTables != 4 || analysis.Tables[0].CreateOffset != 3 {
		t.Fatalf("inventory %+v, %v", analysis, err)
	}
	var out strings.Builder
	rows, found, err := DumpTableToCSV(strings.NewReader(source), "public.\"User\"", &out)
	if !found || err != nil || rows != 3 || out.String() != "id,name\n1,\" Ada \"\n2,\\N\n3,\n" {
		t.Fatalf("rows %d, output %q, error %v", rows, out.String(), err)
	}
	out.Reset()
	_, ok, err := ExtractSQLTable(strings.NewReader(source), "public.\"User\"", &out)
	if !ok || err != nil || strings.Contains(out.String(), "99") || strings.Contains(out.String(), "else") || strings.Count(out.String(), "INSERT") != 2 {
		t.Fatalf("extracted %q, %v", out.String(), err)
	}
}

func TestDumpCSVRejectsAmbiguity(t *testing.T) {
	for _, input := range []string{
		"INSERT INTO t VALUES (now(),2);", "INSERT INTO t VALUES (X'43');", "INSERT INTO t VALUES (_binary 'x');",
		"INSERT INTO t VALUES (1) ON DUPLICATE KEY UPDATE x=VALUES(x);",
		"INSERT INTO t (a,b) VALUES (1,2); INSERT INTO t (b,a) VALUES (3,4);",
		"INSERT INTO t VALUES ('C:\\temp\\new');",
		"COPY t (a,b) FROM stdin;\n1\n\\.\n",
		"COPY t (v) FROM stdin WITH CSV;\nx\n\\.\n",
		"USE a; INSERT INTO t VALUES (1); USE b; INSERT INTO t VALUES (2);",
		"SET search_path = a; INSERT INTO t VALUES (1); SET search_path = b; INSERT INTO t VALUES (2);",
		"INSERT INTO t VALUES (1); ALTER TABLE t-a ADD id INTEGER;",
		"/*/ INSERT INTO t VALUES (1);",
		"CREATE FUNCTION f() RETURNS void AS $q$ BEGIN;INSERT INTO t VALUES (1);END; $q$;",
		"DELIMITER $$\nCREATE PROCEDURE test() BEGIN INSERT INTO t VALUES (1); END$$",
		"\xff\xfeC\x00", "INSERT INTO t VALUES ('x\xff');",
	} {
		if _, _, err := DumpTableToCSV(strings.NewReader(input), "t", io.Discard); err == nil {
			t.Errorf("accepted unsupported dump %q", input)
		}
	}
}

func TestDumpQuotedQualifiedTablesAndEmptyValues(t *testing.T) {
	source := "INSERT INTO \x60shop\x60.\x60order-items\x60 (\x60a,b\x60) VALUES (''),(NULL),('\\\\N'); INSERT INTO \x60shop\x60.\x60other\x60 VALUES(2);"
	var out strings.Builder
	rows, found, err := DumpTableToCSV(strings.NewReader(source), "shop.\"order-items\"", &out)
	if err != nil || !found || rows != 3 || out.String() != "\"a,b\"\n\"\"\n\\N\n\\\\N\n" {
		t.Fatalf("rows %d, output %q, error %v", rows, out.String(), err)
	}
}

func TestCleanupLeavesColumnCharsetAlone(t *testing.T) {
	source := "CREATE TABLE t (x VARCHAR(10) CHARACTER SET latin1 COLLATE latin1_bin) DEFAULT CHARSET=latin1 COLLATE=latin1_bin;"
	var out strings.Builder
	summary, err := TransformDump(strings.NewReader(source), &out, DumpTransform{Charset: "utf8mb4", Collation: "utf8mb4_bin"})
	if err != nil || summary.Replacements != 2 || !strings.Contains(out.String(), "CHARACTER SET latin1 COLLATE latin1_bin) DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin") {
		t.Fatalf("cleanup %q, %v", out.String(), err)
	}
	for _, source := range []string{"CREATE DATABASE /*!32312 IF NOT EXISTS*/ shop;", "/*!50013 DEFINER=root@localhost */", "COPY t FROM stdin;\nUSE shop;\n\\.\n"} {
		if _, err := TransformDump(strings.NewReader(source), io.Discard, DumpTransform{RemoveDefiner: true}); err == nil {
			t.Errorf("accepted ambiguous cleanup %q", source)
		}
	}
}

func TestCleanupRejectsPartialRenameAndDefinerRemoval(t *testing.T) {
	for _, input := range []string{"CREATE DATABASE shop; USE `shop`;", "CREATE DEFINER='root'@'localhost' VIEW x AS SELECT 1;"} {
		_, err := TransformDump(strings.NewReader(input), io.Discard, DumpTransform{FromDatabase: "shop", ToDatabase: "newdb", RemoveDefiner: true})
		if err == nil {
			t.Fatalf("accepted partial cleanup %q", input)
		}
	}
}
