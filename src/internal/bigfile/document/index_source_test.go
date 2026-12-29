package document

import (
	"errors"
	"os"
	"testing"
)

func TestIndexSourceHasIndependentHandleAndRejectsReplacement(t *testing.T) {
	doc := openDocumentBytes(t, []byte("a\nb\n"))
	f, err := doc.openIndexSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Fd() == doc.file.Fd() {
		t.Fatal("index shared the viewport handle")
	}
	if err := os.Rename(doc.path, doc.path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc.path, []byte("z\nx\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := doc.StartIndexing(t.Context()); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("replacement error = %v", err)
	}
}

func TestSampleLineEndingSplitCRLF(t *testing.T) {
	const sample = "one\r\ntwo\r"
	if got := sampleLineEnding(sample, true); got != detectLineEnding("one\r\n") {
		t.Fatalf("split CRLF classified as %q", got)
	}
	if got := sampleLineEnding(sample, false); got != detectLineEnding(sample) {
		t.Fatalf("complete CR misclassified as %q", got)
	}
}
