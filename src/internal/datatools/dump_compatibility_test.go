package datatools

import (
	"io"
	"strings"
	"testing"
)

func TestSplitAndExtractPreserveGuardedSchemaChanges(t *testing.T) {
	const prefix = "\\restrict Test123\n"
	const suffix = "\\unrestrict Test123\n"
	const create = "CREATE UNLOGGED TABLE public.t (id int);\n"
	const alter = "ALTER TABLE IF EXISTS ONLY public.t ADD PRIMARY KEY (id);\n"
	const index = "CREATE UNIQUE INDEX t_idx ON ONLY public.t USING btree (id);\n"
	const copyRows = "COPY public.t (id) FROM stdin;\n1\n\\.\n"
	src := "-- PostgreSQL database dump\n" + prefix + create + alter +
		"CREATE TABLE other (id int);\n" + copyRows + index + suffix
	plan, err := PlanDumpSplit(t.Context(), strings.NewReader(src))
	if err != nil || len(plan.Tables) != 2 || plan.Tables[0].InsertOffset != int64(strings.Index(src, "COPY")) {
		t.Fatalf("split inventory %+v, %v", plan.Tables, err)
	}
	var out strings.Builder
	n, err := plan.WriteTable(t.Context(), strings.NewReader(src), "public.t", &out)
	if err != nil || n != int64(out.Len()) || out.String() != prefix+create+alter+copyRows+index+suffix {
		t.Fatalf("split %q (%d), %v", out.String(), n, err)
	}
	out.Reset()
	n, found, err := ExtractSQLTable(strings.NewReader(src), "public.t", &out)
	if err != nil || !found || n != int64(out.Len()) || out.String() != prefix+create+alter+copyRows+index+suffix {
		t.Fatalf("extract %q (%d), %v", out.String(), n, err)
	}
	out.Reset()
	rows, found, err := DumpTableToCSV(strings.NewReader(src), "public.t", &out)
	if err != nil || !found || rows != 1 || out.String() != "id\n1\n" {
		t.Fatalf("CSV %q, %v", out.String(), err)
	}
}

func TestDumpSchemaOnlyAndTemporaryTables(t *testing.T) {
	for _, modifier := range []string{"TEMP", "TEMPORARY", "LOCAL TEMPORARY", "GLOBAL TEMPORARY"} {
		src := "CREATE " + modifier + " TABLE t (id int); ALTER TABLE t ADD PRIMARY KEY (id); CREATE INDEX i ON t USING hash (id);"
		sum, err := AnalyzeSQLDump(strings.NewReader(src), 0)
		if err != nil || len(sum.Tables) != 1 || sum.Tables[0].CreateOffset != 0 || sum.Tables[0].InsertOffset != -1 || sum.InsertTables != 0 {
			t.Fatalf("%s: %+v, %v", modifier, sum, err)
		}
	}
}

func TestDumpRejectsAmbiguousBoundariesAndClientCommands(t *testing.T) {
	for _, src := range []string{
		"INSERT INTO a VALUES ('C:\\');\n-- Bob's table\nINSERT INTO b VALUES (1);",
		"INSERT INTO \x60a\x60 VALUES ('C:\\');\n-- Bob's table\nINSERT INTO b VALUES (1);",
		"CREATE FOREIGN TABLE t (id int); INSERT INTO t VALUES (1);",
		"CREATE INDEX CONCURRENTLY i ON t (id);",
		"/*!40000 ALTER TABLE t ADD PRIMARY KEY (id) */;",
		"\\restrict a\nCREATE TABLE t (id int);\n",
		"\\restrict a\n\\restrict b\n\\unrestrict a\n",
		"\\restrict a\n\\unrestrict b\n",
		"\\restrict a\n\\unrestrict a\nINSERT INTO t VALUES (1);",
		"\\restrict x; SELECT 1;\n",
		"\\connect other\n",
		"SELECT 1;\\restrict a\n\\unrestrict a\n",
	} {
		if _, err := AnalyzeSQLDump(strings.NewReader(src), 0); err == nil {
			t.Errorf("analyzed %q", src)
		}
		if _, err := PlanDumpSplit(t.Context(), strings.NewReader(src)); err == nil {
			t.Errorf("split %q", src)
		}
		if _, _, err := ExtractSQLTable(strings.NewReader(src), "a", io.Discard); err == nil {
			t.Errorf("extracted %q", src)
		}
	}
}

func TestCleanMySQLDirectivesAndStatementBoundaries(t *testing.T) {
	src := "\ufeffCREATE TABLE t (\n  \x60item#\x60 int,\n  KEY \x60k;--'\"\x60 (\x60item#\x60)\n) ENGINE=MyISAM;\n" +
		"/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;\r\n" +
		"/*!50503 SET NAMES utf8mb4 */;\n" +
		"/*!40000 ALTER TABLE \x60t\x60 DISABLE KEYS */;\n" +
		"INSERT INTO t VALUES ('é; /*!50013 DEFINER=root@localhost */'); DROP TABLE x; CREATE TABLE y (id int) ENGINE=MyISAM;\n" +
		"/*!40000 ALTER TABLE \x60t\x60 ENABLE KEYS */;\n"
	var out strings.Builder
	sum, err := TransformDump(strings.NewReader(src), &out, DumpTransform{Engine: "InnoDB", RemoveDefiner: true})
	if err != nil || sum.Replacements != 2 || out.String() != strings.ReplaceAll(src, "MyISAM", "InnoDB") {
		t.Fatalf("clean %q, %+v, %v", out.String(), sum, err)
	}
	for _, bad := range []string{
		"/*!40101 SET sql_mode='NO_BACKSLASH_ESCAPES' */;",
		"/*!40101 SET @a=1; DROP TABLE t */;",
		"/*!40101 SET @a=1 */ DROP TABLE t /* */;",
		"/*!40000 ALTER TABLE t DROP COLUMN a */;",
		"/*!50013 DEFINER=root@localhost */;",
		"DROP TABLE x; DELIMITER $$",
		"CREATE TABLE \x60unterminated (id int);",
	} {
		if _, err := TransformDump(strings.NewReader(bad), io.Discard, DumpTransform{Engine: "InnoDB"}); err == nil {
			t.Errorf("cleaned unsupported input %q", bad)
		}
	}
}
