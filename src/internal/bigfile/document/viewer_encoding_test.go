package document

import (
	"bytes"
	"os"
	"testing"
)

func TestViewerEncodingBypassesAutomaticIndexCache(t *testing.T) {
	doc := openDocumentBytes(t, []byte("one\ntwo\n"))
	if err := doc.StartIndexing(t.Context()); err != nil {
		t.Fatal(err)
	}
	cache := indexCachePath(doc.Path())
	before, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	other, err := OpenFileForViewer(doc.Path(), "UTF-16LE", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if other.IndexProgress().Done {
		t.Fatal("automatic cache loaded under a different encoding")
	}
	if err := other.StartIndexing(t.Context()); err != nil {
		t.Fatal(err)
	}
	if progress := other.IndexProgress(); !progress.Done || progress.Lines != 0 {
		t.Fatalf("manual index = %+v", progress)
	}
	if after, err := os.ReadFile(cache); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("automatic index cache changed under a manual override: %v", err)
	}
}
