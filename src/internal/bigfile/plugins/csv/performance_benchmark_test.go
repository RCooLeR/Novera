package csv

import (
	"bytes"
	"io"
	"testing"
)

func BenchmarkProjectColumns(b *testing.B) {
	const rows = 32768
	body := bytes.Repeat([]byte("42,active,\"Paris, France\",2026-08-14,Engineering,42.50\r\n"), rows)
	opts := ProjectOptions{Delimiter: ',', Columns: []int{2, 0, 4}}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		summary, err := ProjectColumns(b.Context(), bytes.NewReader(body), io.Discard, opts)
		if err != nil || summary.RecordsWritten != rows || summary.BytesRead != int64(len(body)) {
			b.Fatalf("projection = %+v, %v", summary, err)
		}
	}
}
