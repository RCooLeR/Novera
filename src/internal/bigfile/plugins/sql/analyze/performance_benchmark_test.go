package analyze

import (
	"bytes"
	"strings"
	"testing"
)

func BenchmarkAnalyzeInsertDump(b *testing.B) {
	const count = 256
	statement := "INSERT INTO events VALUES (1,'" + strings.Repeat("pending; payload ", 512) + "');\n"
	reader := bytes.NewReader(bytes.Repeat([]byte(statement), count))
	b.SetBytes(reader.Size())
	b.ReportAllocs()
	for b.Loop() {
		summary, err := Analyze(b.Context(), reader, Options{})
		if err != nil || len(summary.Tables) != 1 || len(summary.Tables[0].Regions) != count {
			b.Fatalf("tables = %d, error = %v", len(summary.Tables), err)
		}
		if last := summary.Tables[0].Regions[count-1]; last.EndOffset != reader.Size()-1 {
			b.Fatalf("last region = %+v", last)
		}
	}
}
