package replace

import (
	"errors"
	"strings"
	"testing"
)

func TestSQLReplaceRejectsDoubleQuotedEscapeMode(t *testing.T) {
	const header = "-- MySQL dump 10.13\nSET SESSION SQL_MODE=\""
	for _, pad := range []int{0, 4096 - len(header) - 3, 65536 - len(header) - 4} {
		src := header + strings.Repeat(" ", pad) + "no_backslash_escapes,STRICT_ALL_TABLES\";\nINSERT INTO t VALUES ('say \"old\"');"
		_, _, err := runSQLPlainReplace(t, src, "old", "new", BatchOptions{ChunkSize: 4096})
		if !errors.Is(err, ErrUnsupportedSQLReplaceContext) || !strings.Contains(err.Error(), "NO_BACKSLASH_ESCAPES at byte") {
			t.Fatalf("mode with %d padding bytes: %v", pad, err)
		}
	}
	src := "INSERT INTO t VALUES (\"NO_BACKSLASH_ESCAPES\", 'old');"
	out, n, err := runSQLPlainReplace(t, src, "old", "new", BatchOptions{})
	if err != nil || n != 1 || out != strings.Replace(src, "old", "new", 1) {
		t.Fatalf("ordinary value: %q, %d, %v", out, n, err)
	}
}

func TestSQLReplaceChecksBothEscapeInterpretations(t *testing.T) {
	for _, find := range []string{"NEW-SITE", "D:\\new-site", "d:\\new-site's", "\new-site"} {
		src := "INSERT INTO f VALUES ('D:\\new-site''s\\a.png'),('new-site');"
		_, _, err := runSQLPlainReplace(t, src, find, "shop", BatchOptions{CaseInsensitive: true, WholeWord: true})
		if !errors.Is(err, ErrUnsupportedSQLReplaceContext) || !strings.Contains(err.Error(), "escaped literal at byte") {
			t.Fatalf("find %q: %v", find, err)
		}
	}
}

func TestSQLReplacementCountsOnlyCompleteBinaryTokens(t *testing.T) {
	src := "SELECT 0x1,0B101,0Xabcdef,0b0,0b2,0x,0x11invalid,name0x10,é0b0,'0x1',\"0x2\",/* 0x1 */ 0x" + strings.Repeat("a", 65537)
	var out strings.Builder
	report, err := ReplaceSQLPlainWithReport(t.Context(), strings.NewReader(src), &out, int64(len(src)), []byte("absent"), []byte("new"), BatchOptions{ChunkSize: 4096})
	if err != nil || report.BinaryLiterals != 5 || out.String() != src {
		t.Fatalf("report %+v, %v", report, err)
	}
}

func TestSQLReplacementDistinguishesExecutableComments(t *testing.T) {
	src := "/* old */ /*!50001 VIEW v AS SELECT 'OLD', 'old' */;\n" +
		"/*M!50001 VIEW v2 AS SELECT 'folder' */;\n" +
		"/*!50001 VIEW v3 AS SELECT '" + strings.Repeat(" ", 65535) + "old' */;\n" +
		"INSERT INTO t VALUES ('old');"
	var out strings.Builder
	report, err := ReplaceSQLPlainWithReport(t.Context(), strings.NewReader(src), &out, int64(len(src)), []byte("old"), []byte("new"),
		BatchOptions{CaseInsensitive: true, WholeWord: true, ChunkSize: 4096})
	if err != nil || report.Matches != 1 || report.Comments != 1 || report.ExecutableComments != 3 ||
		report.MatchingExecutableComments != 2 || out.String() != strings.Replace(src, "VALUES ('old')", "VALUES ('new')", 1) {
		t.Fatalf("report %+v, %v", report, err)
	}
}
