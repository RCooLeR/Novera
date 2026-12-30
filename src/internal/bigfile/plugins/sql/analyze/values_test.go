package analyze

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestAnalyzeValuesKeepHazardsAndMetadata(t *testing.T) {
	const row = "(1,'INSERT INTO hidden; ''quotes'' \\' escape',-3.5),\r\n"
	prefix := "-- MySQL dump 10.13\nINSERT INTO logs VALUES\n" + strings.Repeat(row, 24) + "(0,'MySQL dump',2)"
	for _, tc := range []struct {
		tail string
		err  error
	}{
		{";\nCREATE TABLE a (id INT) CHARSET=utf8mb4 COLLATE=utf8mb4_bin;\nREPLACE INTO logs VALUES(1);", nil},
		{" INSERT INTO nested VALUES(1);", ErrAmbiguousStatement},
		{" $body$;", ErrUnsupportedCompoundStatement},
		{"\n\\watch\n", ErrUnsupportedCompoundStatement},
		{"\r\nDELIMITER $$\n", ErrUnsupportedDelimiter},
		{", q'[text]');", ErrUnsupportedLexicalConstruct},
		{", 'unterminated", ErrUnsupportedLexicalConstruct},
		{" <<label>>;", ErrUnsupportedLexicalConstruct},
	} {
		data := []byte(prefix + tc.tail + strings.Repeat(" ", analyzerCarrySize))
		for _, at := range []int{len(prefix) - 3, len(prefix), len(prefix) + 1, len(data)} {
			got, err := Analyze(t.Context(), memReader{data: data}, Options{ChunkSize: analyzerCarrySize + at})
			if !errors.Is(err, tc.err) || (err != nil && !reflect.DeepEqual(got, Summary{})) {
				t.Fatalf("tail %q seam %d: got %+v, %v, want %v", tc.tail, at, got, err, tc.err)
			}
			if err == nil && (!got.MysqldumpHeader || got.Charsets["utf8mb4"] != 1 || got.Collations["utf8mb4_bin"] != 1 ||
				len(got.Tables) != 2 || len(got.Tables[0].Regions) != 2 || got.Tables[0].Regions[0].EndOffset != int64(len(prefix)+1)) {
				t.Fatalf("tail %q seam %d: unexpected metadata %+v", tc.tail, at, got)
			}
		}
	}
}

func TestAnalyzeInterleavedDenseRegions(t *testing.T) {
	const group = "REPLACE INTO logs VALUES(1);\nINSERT INTO logs VALUES(2);\nCREATE TABLE logs(i INT);\n"
	data := []byte(strings.Repeat(group, 1453))
	got, err := Analyze(t.Context(), memReader{data: data}, Options{ChunkSize: analyzerCarrySize + 17})
	if err != nil || len(got.Tables) != 1 || len(got.Tables[0].Regions) != 3*1453 {
		t.Fatalf("tables %d, err %v", len(got.Tables), err)
	}
	kinds := []RegionKind{RegionReplace, RegionInsert, RegionCreate}
	start := int64(0)
	for i, r := range got.Tables[0].Regions {
		end := start + int64(bytes.IndexByte(data[start:], ';')) + 1
		if r.StartOffset != start || r.EndOffset != end || r.Kind != kinds[i%3] {
			t.Fatalf("region %d: %+v", i, r)
		}
		start = end + 1
	}
}

func FuzzValueMask(f *testing.F) {
	for _, s := range []string{"a", "x'\\y", "''", ";INSERT INTO t", "\\'", "Київ", "line\r\nline"} {
		f.Add(s, uint16(5))
	}
	f.Fuzz(func(t *testing.T, value string, at uint16) {
		if len(value) > 8192 {
			t.Skip()
		}
		encoded := strings.NewReplacer("\\", "\\\\", "'", "''", "\r", "\\r", "\n", "\\n").Replace(value)
		raw := []byte("('" + encoded + "',2)")
		masked := bytes.Clone(raw)
		stop := 1 + int(at)%len(raw)
		run := maskValues(raw[:stop], masked, 0)
		want := bytes.Clone(raw)
		if stop >= len(encoded)+4 {
			for i := 1; i < len(encoded)+3; i++ {
				want[i] = ' '
			}
			if run.end != stop {
				t.Fatalf("complete string stopped at %d, want %d", run.end, stop)
			}
		} else if run.end != 1 {
			t.Fatalf("incomplete string consumed %d bytes", run.end)
		}
		if !bytes.Equal(masked, want) {
			t.Fatalf("mask %q, want %q", masked, want)
		}
	})
}
