package reshape

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestStandardStringBoundariesInReshapeAndSample(t *testing.T) {
	for _, banner := range []string{"PRAGMA foreign_keys=OFF;\n", "--\r\n-- PostgreSQL database dump\r\n--\r\n"} {
		const first = "(1,'C:\\')"
		const second = "(2,'a); -- b')"
		const prefix = "INSERT INTO t VALUES "
		src := banner + prefix + first + "," + second + ";"
		out, sum := run(t, src, Options{Mode: ModeSingleRow})
		if sum.RowsSeen != 2 || !strings.Contains(out, prefix+first+";\n"+prefix+second+";") {
			t.Fatalf("unexpected reshaped values: %q", out)
		}
		got, rows, _, err := SampleInsertRows([]byte(src), 1)
		if err != nil || rows != 1 || string(got) != banner+prefix+first+";\n" {
			t.Fatalf("sample = %q, rows = %d, %v", got, rows, err)
		}
	}
}

func TestRejectAmbiguousReshapeAndSample(t *testing.T) {
	for _, src := range []string{
		"INSERT INTO t VALUES (1,'C:\\');\nINSERT INTO t VALUES (2,'a); -- b');",
		"INSERT INTO t VALUES (1,'C:\\'AS x);\nINSERT INTO t VALUES (2,'a); -- b');",
		"SET sql_mode='NO_BACKSLASH_ESCAPES'; INSERT INTO t VALUES (1);",
		"/*!40101 SET SQL_MODE='NO_BACKSLASH_ESCAPES' */; INSERT INTO t VALUES (1);",
		"-- removed\rINSERT INTO t VALUES (1);",
		"--\rINSERT INTO t VALUES (1);",
		"-- PostgreSQL database dump\nINSERT INTO t VALUES (E'a\\'b');",
	} {
		_, err := ReshapeInserts(t.Context(), strings.NewReader(src), io.Discard, Options{Mode: ModeSingleRow})
		if !errors.Is(err, ErrUnsupportedLexicalConstruct) {
			t.Errorf("reshape %q: %v", src, err)
		}
		if _, _, _, err := SampleInsertRows([]byte(src), 1); !errors.Is(err, ErrUnsupportedLexicalConstruct) {
			t.Errorf("sample %q: %v", src, err)
		}
	}
}

func TestStatementDependentTuples(t *testing.T) {
	for _, expression := range []string{
		"LAST_INSERT_ID()", "last_insert_rowid()", "lastval()", "currval('seq')",
		"ScOpE_IdEnTiTy()", "@@IDENTITY", "(SELECT MAX(id)+1 FROM t)", "coalesce(row_count(), 1)",
	} {
		for _, mode := range []Mode{ModeSingleRow, ModeMultiRow} {
			src := "INSERT INTO t VALUES (1),(" + expression + ");"
			if mode == ModeMultiRow {
				src = "INSERT INTO t VALUES (1); INSERT INTO t VALUES (" + expression + ");"
			}
			_, err := ReshapeInserts(t.Context(), strings.NewReader(src), io.Discard, Options{Mode: mode})
			if !errors.Is(err, ErrUnsupportedInsert) {
				t.Errorf("%s: reshaped %q: %v", mode, expression, err)
			}
			if _, _, _, err := SampleInsertRows([]byte(src), 1); !errors.Is(err, ErrUnsupportedInsert) {
				t.Errorf("sampled %q: %v", src, err)
			}
		}
	}
	const safe = "INSERT INTO t VALUES ('LAST_INSERT_ID()'),('@@identity'),(COALESCE(NULL, /* SELECT */ 1));"
	out, summary := run(t, safe, Options{Mode: ModeSingleRow})
	if summary.RowsSeen != 3 || !strings.Contains(out, "/* SELECT */") {
		t.Fatalf("changed protected values: %q", out)
	}
}
