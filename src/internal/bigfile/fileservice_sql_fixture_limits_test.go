package bigfile

import (
	"strings"
	"testing"

	sqlanalyze "novera/internal/bigfile/plugins/sql/analyze"
)

func TestSQLFixtureTruncationReportsBudgetBeforeLexicalTail(t *testing.T) {
	source := "INSERT INTO t VALUES (1,'first'),(2,'" + strings.Repeat("x", 256) + "');"
	sample, rows, read, err := sampleInsertRowsCountWithLimit(t.Context(), strings.NewReader(source), 0, int64(len(source)), 2, sqlanalyze.MySQLStrings, 64)
	if err == nil || !strings.Contains(err.Error(), "64-byte memory limit") || strings.Contains(err.Error(), "unterminated") || sample != nil || rows != 0 || read < 64 || read > int64(len(source)) {
		t.Fatalf("bounded fixture: sample=%q rows=%d read=%d error=%v", sample, rows, read, err)
	}
}

func TestSQLFixtureLargeInsertKeepsFirstCompleteRows(t *testing.T) {
	const head = "INSERT INTO t(id,name) VALUES (1,COALESCE(');','z'))"
	source := head + ",(2,'" + strings.Repeat("x", int(maxFixtureSampleBytes)) + "');"
	sample, rows, read, err := sampleInsertRowsCount(t.Context(), strings.NewReader(source), 0, int64(len(source)), 1, sqlanalyze.MySQLStrings)
	if err != nil || string(sample) != head+";" || rows != 1 || read != int64(len(source)) {
		t.Fatalf("sample %q rows %d read %d, %v", sample, rows, read, err)
	}
}

func TestSQLFixtureLargeInsertRefusesUnsafeRemainder(t *testing.T) {
	const head = "INSERT INTO t VALUES (1,'first'),(2,'"
	for _, tail := range []string{"') ON DUPLICATE KEY UPDATE v=1;", "'),(LAST_INSERT_ID());", "'),(3,/*!00000 SQL */1);", "'); DELETE FROM t;", "'); INSERT INTO t VALUES(5);", "')", "'); COPY x FROM STDIN;", "') ,;"} {
		source := head + strings.Repeat("x", (64<<10)-32-len(head)-6) + tail
		sample, rows, _, err := sampleInsertRowsCountWithLimit(t.Context(), strings.NewReader(source), 0, int64(len(source)), 1, sqlanalyze.MySQLStrings, 64)
		if err == nil || sample != nil || rows != 0 {
			t.Fatalf("unsafe tail %q: sample=%q rows=%d err=%v", tail, sample, rows, err)
		}
	}
}
