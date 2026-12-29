package analyze

import (
	"strings"
	"testing"
)

func TestAnalyzeRejectsDatabaseSwitchAndPartialNames(t *testing.T) {
	for _, input := range []string{
		"USE a; CREATE TABLE t(x int); USE b; INSERT INTO t VALUES(2);",
		"CREATE TABLE t(x int); USE b; INSERT INTO t VALUES(2);",
		"SET SEARCH_PATH=a;CREATE TABLE t(x int); SET SESSION SEARCH_PATH=b; INSERT INTO t VALUES(2);",
		"CREATE TABLE a@b (id int);",
		"I\x00N\x00",
	} {
		sum, err := Analyze(t.Context(), memReader{data: []byte(input)}, Options{ChunkSize: 5})
		if err == nil || len(sum.Tables) != 0 {
			t.Errorf("accepted %q: %+v, %v", input, sum, err)
		}
	}
	for _, verb := range []string{"CREATE TABLE t(id int);", "INSERT INTO t VALUES(1);"} {
		sum, err := Analyze(t.Context(), memReader{data: []byte("\ufeff" + verb + strings.Repeat(" ", analyzerCarrySize))}, Options{ChunkSize: 7})
		if err != nil || len(sum.Tables) != 1 || sum.Tables[0].Regions[0].StartOffset != 3 {
			t.Errorf("BOM results %+v, %v", sum, err)
		}
	}
}

func TestAnalyzeDenseInsertsOnlyMergeAcrossRawWhitespace(t *testing.T) {
	const row = "INSERT INTO t VALUES (1);\r\n"
	input := strings.Repeat(row, 280) + "/* skipped */" + strings.Repeat(row, 30) + "UPDATE t SET a=2;" + strings.Repeat(row, 20)
	for _, size := range []int{7, 1031, 16384} {
		sum, err := Analyze(t.Context(), memReader{data: []byte(input)}, Options{ChunkSize: size})
		if err != nil || len(sum.Tables) != 1 {
			t.Fatalf("chunk %d: %v", size, err)
		}
		if len(sum.Tables[0].Regions) != 258 {
			t.Fatalf("chunk %d: %d regions", size, len(sum.Tables[0].Regions))
		}
		count := 0
		for _, r := range sum.Tables[0].Regions {
			raw := input[r.StartOffset:r.EndOffset]
			if strings.Contains(raw, "skipped") || strings.Contains(raw, "UPDATE") {
				t.Fatalf("included unrelated text: %q", raw)
			}
			count += strings.Count(raw, "INSERT")
		}
		if count != 330 {
			t.Fatal(count)
		}
	}
}

func TestAnalyzeStandardDumpBackslashesAndExternalKeys(t *testing.T) {
	for _, header := range []string{"PRAGMA foreign_keys=OFF;\n", "--\n-- PostgreSQL database dump\n--\n"} {
		input := header + "INSERT INTO a VALUES ('C:\\');\nINSERT INTO b VALUES ('it; -- ok');\nINSERT INTO c VALUES (1);\n"
		for _, size := range []int{7, 1 << 20} {
			sum, err := Analyze(t.Context(), memReader{data: []byte(input)}, Options{ChunkSize: size})
			if err != nil || sum.InsertTables != 3 || sum.ExternalDDL {
				t.Fatalf("%s %d: %+v, %v", header, size, sum, err)
			}
		}
	}
	for _, tail := range []string{"ALTER TABLE t ADD PRIMARY KEY(id);", "CREATE UNIQUE INDEX idx ON t (id);"} {
		sum, err := Analyze(t.Context(), memReader{data: []byte("CREATE TABLE t(id INT);" + tail)}, Options{})
		if err != nil || !sum.ExternalDDL {
			t.Fatalf("missed %s: %+v, %v", tail, sum, err)
		}
	}
}

func TestAnalyzeMultilineClientWordColumns(t *testing.T) {
	input := "CREATE TABLE t (\n remark text,\n rem integer,\n prompt varchar(32),\n go int\n);"
	sum, err := Analyze(t.Context(), memReader{data: []byte(input)}, Options{ChunkSize: 8})
	if err != nil || len(sum.Tables) != 1 {
		t.Fatalf("%+v %v", sum, err)
	}
}
