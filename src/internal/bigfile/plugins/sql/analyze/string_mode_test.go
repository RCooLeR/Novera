package analyze

import (
	"strings"
	"testing"
)

func TestRejectAmbiguousStatementOwnership(t *testing.T) {
	for _, sql := range []string{
		"CREATE TABLE IF NOT EXISTS 'users' (id integer);",
		"CREATE TABLE 'users' (id integer);",
		"INSERT INTO 'my table' VALUES (1);",
		"REPLACE INTO 'my table' VALUES (1);",
		"INSERT INTO db.'my table' VALUES (1);",
		"BEGIN TRANSACTION;\nINSERT INTO a VALUES ('C:\\');\nINSERT INTO b VALUES ('it; -- ok');\nINSERT INTO c VALUES (1);",
		"INSERT INTO a VALUES ('C:\\'AS x);\nINSERT INTO b VALUES ('it; -- ok');",
		"-- MySQL dump 10.13\nSET SESSION SQL_MODE='NO_BACKSLASH_ESCAPES';\nINSERT INTO t VALUES (1);",
		"/*!40101 SET sql_mode = 'no_backslash_escapes' */;\nINSERT INTO t VALUES (1);",
		"-- removed\rINSERT INTO t VALUES (9);\nCREATE TABLE t (id int);",
		"# removed\rINSERT INTO t VALUES (9);",
		"-- removed\r",
	} {
		input := []byte(sql + strings.Repeat(" ", analyzerCarrySize))
		for _, size := range []int{analyzerCarrySize + 1, len(input)} {
			sum, err := Analyze(t.Context(), memReader{data: input}, Options{ChunkSize: size})
			if err == nil || len(sum.Tables) != 0 {
				t.Fatalf("accepted %q with chunk %d: %+v, %v", sql, size, sum, err)
			}
		}
	}
}

func TestKeepWordApostropheAcrossSnapshots(t *testing.T) {
	const prefix = "INSERT INTO t (name, sql_mode) VALUES ('O"
	src := prefix + "\\'Reilly','NO_BACKSLASH_ESCAPES');" + strings.Repeat(" ", analyzerCarrySize)
	for i := 0; i < 4; i++ {
		sum, err := Analyze(t.Context(), memReader{data: []byte(src)}, Options{ChunkSize: analyzerCarrySize + len(prefix) + i})
		if err != nil || sum.InsertTables != 1 {
			t.Fatalf("seam %d: %+v, %v", i, sum, err)
		}
	}
}

func TestKeepCRInsideStringAndCRLFComments(t *testing.T) {
	const src = "-- ignored\r\nCREATE TABLE IF NOT EXISTS \"if_quoted\" (v text);\nINSERT INTO \"if_quoted\" VALUES ('x\rNO_BACKSLASH_ESCAPES');"
	input := []byte(src + strings.Repeat(" ", analyzerCarrySize))
	sum, err := Analyze(t.Context(), memReader{data: input}, Options{ChunkSize: analyzerCarrySize + len("-- ignored\r")})
	if err != nil || len(sum.Tables) != 1 || len(sum.Tables[0].Regions) != 2 {
		t.Fatalf("unexpected regions %+v, %v", sum.Tables, err)
	}
}
