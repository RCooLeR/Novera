package exportx

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"novera/internal/bigfile/document"
)

func TestExportByteRangesOptionalSeparators(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "ranges.txt")
	if err := os.WriteFile(src, []byte("a; omit b;"), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := document.OpenFile(src)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	for _, separate := range []bool{false, true} {
		want := "a;b;"
		if separate {
			want = "a;\nb;"
		}
		path := filepath.Join(dir, fmt.Sprintf("out-%t.txt", separate))
		var total, done int64
		sum, err := ExportByteRanges(t.Context(), doc, src, path, [][2]int64{{0, 2}, {8, 10}}, Options{SeparateRanges: separate, ComputeSHA256: true, Progress: func(n, max int64) { done = n; total = max }})
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want || done != int64(len(want)) || total != done || sum.BytesWritten != done || sum.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) {
			t.Fatalf("summary %+v, progress %d/%d, output %q, %v", sum, done, total, got, err)
		}
	}
}
