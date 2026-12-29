package document

import (
	"context"
	"errors"
	"testing"
)

func TestDeferredIndexCancellationAndRetry(t *testing.T) {
	doc := openDocumentBytes(t, []byte("one\ntwo\nthree\n"))
	doc.deferIndex = true
	if !doc.IndexDeferred() || doc.IndexFailed() {
		t.Fatal("initially deferred source should allow an explicit scan")
	}
	var installs int
	commit := func(install func() error) error {
		installs++
		return install()
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := doc.ScanLineIndex(ctx, func(int64) { cancel() }, commit)
	if !errors.Is(err, context.Canceled) || installs != 0 || doc.IndexProgress().Done || !doc.IndexFailed() {
		t.Fatalf("cancelled scan = %v, installs = %d", err, installs)
	}
	var done int64
	if err := doc.ScanLineIndex(t.Context(), func(n int64) { done = n }, commit); err != nil {
		t.Fatal(err)
	}
	if installs != 1 || done != doc.Size() || doc.IndexFailed() || doc.IndexDeferred() || !doc.IndexProgress().Done {
		t.Fatalf("retry installs = %d, done = %d, progress = %+v", installs, done, doc.IndexProgress())
	}
}

func TestFailedBackgroundIndexCanBeRetriedWithoutReplacingDocument(t *testing.T) {
	doc := openDocumentBytes(t, []byte("one\ntwo\n"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := doc.StartIndexing(ctx); !errors.Is(err, context.Canceled) || !doc.IndexFailed() {
		t.Fatalf("failed background index = %v", err)
	}
	original := doc.idx
	if err := doc.ScanLineIndex(t.Context(), func(int64) {}, func(install func() error) error { return install() }); err != nil {
		t.Fatal(err)
	}
	if doc.idx != original || doc.IndexFailed() || !doc.IndexProgress().Done {
		t.Fatal("retry failed to install a complete index into the existing document")
	}
}
