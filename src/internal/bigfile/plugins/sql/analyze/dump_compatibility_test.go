package analyze

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestAnalyzeMysqldumpVersionedViewSequenceAndInlineClauses(t *testing.T) {
	view := "/*!50001 CREATE ALGORITHM=UNDEFINED */\n/*!50013 DEFINER=`root`@`localhost` SQL SECURITY DEFINER */\n/*!50001 VIEW `v` AS SELECT 'literal; INSERT hidden' AS value FROM `t` */;\n"
	source := "/*!999999\\- enable the sandbox mode */\nCREATE TABLE t (id int, shape geometry /*!80003 SRID 4326 */, CHECK (id>0) /*!80016 NOT ENFORCED */) /*!50100 TABLESPACE `space` */;\nINSERT INTO t VALUES (1,NULL);\n" + view + strings.Repeat(" ", 2*analyzerCarrySize)
	for _, chunk := range []int{1, 7, analyzerCarrySize + 3} {
		input := source
		if chunk < 1024 {
			input = strings.TrimRight(source, " ")
		}
		summary, err := Analyze(t.Context(), memReader{data: []byte(input)}, Options{ChunkSize: chunk})
		if err != nil || len(summary.Tables) != 1 || summary.Tables[0].Name != "t" || summary.DefinerCount != 1 {
			t.Fatalf("chunk %d: summary=%+v error=%v", chunk, summary, err)
		}
		for _, region := range summary.Tables[0].Regions {
			if strings.Contains(source[region.StartOffset:region.EndOffset], "VIEW") {
				t.Fatal("view became a table extraction region")
			}
		}
	}
	for _, unsafe := range []string{
		strings.Replace(view, "VIEW `v` AS SELECT", "VIEW `v` AS INSERT INTO hidden VALUES (1) SELECT", 1),
		strings.Replace(view, "SQL SECURITY DEFINER", "SQL SECURITY DEFINER; INSERT INTO hidden VALUES (1)", 1),
		"/*!50001 CREATE ALGORITHM=UNDEFINED */ TABLE hidden (id int);",
	} {
		if _, err := Analyze(t.Context(), memReader{data: []byte(unsafe)}, Options{}); err == nil {
			t.Fatalf("unsafe executable fragments accepted: %q", unsafe)
		}
	}
}

func TestAnalyzePairedPGDumpRestrictions(t *testing.T) {
	source := "-- PostgreSQL database dump\n\\restrict abc123\nCREATE TABLE public.t (id integer);\nINSERT INTO public.t VALUES (1);\n\\unrestrict abc123\n" + strings.Repeat(" ", 2*analyzerCarrySize)
	for _, chunk := range []int{1, 7, 4096} {
		input := source
		if chunk < 1024 {
			input = strings.TrimRight(source, " ")
		}
		summary, err := Analyze(t.Context(), memReader{data: []byte(input)}, Options{ChunkSize: chunk})
		if err != nil || len(summary.Tables) != 1 {
			t.Fatalf("chunk %d: summary=%+v error=%v", chunk, summary, err)
		}
	}
	for _, bad := range []string{
		"\\restrict abc\nCREATE TABLE t (id int);",
		"\\restrict abc\n\\unrestrict def\n",
		"\\restrict abc\n\\restrict abc\n\\unrestrict abc\n",
		"\\restrict abc\n\\unrestrict abc\nINSERT INTO t VALUES (1);",
		"\\restrict abc; SELECT 1;\n",
		"\\connect remote\n",
		"\\restrict\u00a0abc\n\\unrestrict abc\n",
		"\\restrict\rabc\n\\unrestrict abc\n",
	} {
		if _, err := Analyze(t.Context(), memReader{data: []byte(bad)}, Options{}); err == nil {
			t.Fatalf("invalid client sequence accepted: %q", bad)
		}
	}
}

func TestAnalyzeLexicalAndDelimiterErrorsHaveAbsoluteOffsets(t *testing.T) {
	prefix := "CREATE TABLE t (id int);\n" + strings.Repeat(" ", analyzerCarrySize+10)
	for _, tc := range []struct {
		tail     string
		cause    error
		relative int
	}{
		{"[name]", ErrUnsupportedLexicalConstruct, 0},
		{"INSERT INTO t VALUES ('unterminated", ErrUnsupportedLexicalConstruct, len("INSERT INTO t VALUES (")},
		{"\x00", ErrUnsupportedLexicalConstruct, 0},
		{"  DELIMITER $$\n", ErrUnsupportedDelimiter, 2},
	} {
		for _, chunk := range []int{257, 4096} {
			_, err := Analyze(t.Context(), memReader{data: []byte(prefix + tc.tail)}, Options{ChunkSize: chunk})
			want := fmt.Sprintf("byte %d", len(prefix)+tc.relative)
			if !errors.Is(err, tc.cause) || !strings.Contains(err.Error(), want) {
				t.Fatalf("chunk %d tail %q: error=%v, want %s", chunk, tc.tail, err, want)
			}
		}
	}
}
