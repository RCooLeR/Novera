package document

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestViewerDetectsUTF16WhenSampleEndsInsidePair(t *testing.T) {
	prefix := bytes.Repeat([]byte{'a', 0}, 32)
	prefix = append(prefix, 0x3d, 0xd8)
	meta := detectMetadata("log.txt", int64(len(prefix)+2), prefix)
	if meta.Binary || meta.Encoding != "UTF-16LE" {
		t.Fatalf("truncated sample: %+v", meta)
	}
	for _, binary := range [][]byte{bytes.Repeat([]byte{0}, 64), bytes.Repeat([]byte{7, 0, 0, 0}, 64)} {
		if meta := detectMetadata("raw", int64(len(binary)), binary); !meta.Binary {
			t.Fatalf("binary accepted: %+v", meta)
		}
	}
}

func TestOpenFileDetectsUTF8WhenSampleEndsInsideRune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "split-rune.txt")
	content := bytes.Repeat([]byte{'a'}, openSampleSize-1)
	content = append(content, []byte("€ tail")...)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	if got := doc.Metadata().Encoding; got != "UTF-8" {
		t.Fatalf("encoding = %q, want UTF-8", got)
	}
	if doc.Metadata().Binary {
		t.Fatal("valid UTF-8 prefix seam was classified as binary")
	}
}
