package csv

import (
	"bytes"
	stdcsv "encoding/csv"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestProjectionMatchesStandardCSVWithMixedRows(t *testing.T) {
	for _, delim := range []rune{',', '\t', ';', 'λ'} {
		t.Run(string(delim), func(t *testing.T) {
			input := strings.ReplaceAll("a|b|c\n"+
				"1|\"a|b\"|\"say \"\"hi\"\"\"\r\n"+
				"2|\"optional\"|end\n"+
				"3|\"line\nnext\"|Київ\n"+
				"4|\"line\r\nnext\"|\"embedded\rCR\"\n"+
				"5|\u00a0leading|\\.\n"+
				"6|  pad|\xff\n"+
				"7||\r\n"+
				"8|"+strings.Repeat("a", 140*1024)+"|long\n"+
				"9|x|y\n10|z|tail", "|", string(delim))
			direct := stdcsv.NewReader(strings.NewReader(input))
			direct.Comma = delim
			rows, err := direct.ReadAll()
			if err != nil {
				t.Fatal(err)
			}
			var want bytes.Buffer
			w := stdcsv.NewWriter(&want)
			w.Comma = delim
			for _, row := range rows {
				if err := w.Write([]string{row[2], row[1], row[0]}); err != nil {
					t.Fatal(err)
				}
			}
			w.Flush()
			if err := w.Error(); err != nil {
				t.Fatal(err)
			}
			for _, step := range []int{7, 67, len(input)} {
				var out bytes.Buffer
				src := &seamReader{data: []byte(input), step: step}
				got, err := ProjectColumns(t.Context(), src, &out, ProjectOptions{Delimiter: delim, Columns: []int{2, 1, 0}})
				if err != nil || !bytes.Equal(out.Bytes(), want.Bytes()) || got.BytesRead != int64(len(input)) ||
					got.RecordsWritten != int64(len(rows)) || got.RecordsRead != got.RecordsWritten {
					t.Fatalf("step %d: summary %+v, err %v, output bytes %d, want %d", step, got, err, out.Len(), want.Len())
				}
			}
		})
	}
}

func TestProjectionPreservesErrorsAfterBufferedRecords(t *testing.T) {
	const prefix = "a,b\n1,one\n2,\"two\nlines\"\n"
	for _, tail := range []string{"3,\"open\n", "4,ab\"cd\n", "5,\"a,b\"oops\n", "6,\"\"\"q\"\"\"x\n"} {
		input := prefix + tail
		_, want := stdcsv.NewReader(strings.NewReader(input)).ReadAll()
		summary, got := ProjectColumns(t.Context(), strings.NewReader(input), io.Discard, ProjectOptions{Columns: []int{0}})
		if want == nil || !reflect.DeepEqual(got, want) || summary.RecordsWritten != 3 {
			t.Fatalf("tail %q: got %v, want %v, summary %+v", tail, got, want, summary)
		}
	}
	_, err := ProjectColumns(t.Context(), strings.NewReader(prefix+"3,"+strings.Repeat("a", 20)+"\n"),
		io.Discard, ProjectOptions{Columns: []int{0}, MaxRecordBytes: 16})
	assertRecordLimitError(t, err, 4, int64(len(prefix)), 16)
	_, err = ProjectColumns(t.Context(), strings.NewReader(prefix+strings.Repeat(",", MaxCSVFieldsPerRecord)+"\n"),
		io.Discard, ProjectOptions{Columns: []int{0}})
	assertFieldLimitError(t, err, 4, int64(len(prefix)), MaxCSVFieldsPerRecord+1)
}

func FuzzBufferedProjectionRoundTrip(f *testing.F) {
	for _, row := range []string{"1,\"a,b\",c\r\n", "\"x\"\"y\",\"a\nb\",,\n", "1,2,3\nnext", "x,\xff\n", "\"bad\"q,\n"} {
		f.Add([]byte(row), byte(','))
	}
	f.Fuzz(func(t *testing.T, data []byte, delim byte) {
		if delim >= 128 || ValidateDelimiter(rune(delim)) != nil || len(data) > 32*1024 {
			t.Skip()
		}
		var p bufferedProjection
		fields, size, lines := p.scan(data, delim)
		if fields == 0 {
			return
		}
		r := stdcsv.NewReader(bytes.NewReader(data[:size]))
		r.Comma = rune(delim)
		row, err := r.Read()
		if err != nil || len(row) != fields || int(r.InputOffset()) != size || bytes.Count(data[:size], []byte{'\n'}) != lines {
			t.Fatalf("accepted incompatible record, fields %d, size %d, lines %d, err %v", fields, size, lines, err)
		}
		if _, err := r.Read(); !errors.Is(err, io.EOF) {
			t.Fatalf("unexpected additional record: %v", err)
		}
		var want, got bytes.Buffer
		w := stdcsv.NewWriter(&want)
		w.Comma = rune(delim)
		if err := w.Write(row); err != nil {
			t.Fatal(err)
		}
		w.Flush()
		for i := range fields {
			if i > 0 {
				got.WriteByte(delim)
			}
			got.Write(data[p.starts[i] : p.starts[i+1]-1])
		}
		got.WriteByte('\n')
		if !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Fatalf("projected %q, want %q", got.Bytes(), want.Bytes())
		}
	})
}
