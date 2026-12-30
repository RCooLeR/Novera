package bigfile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"novera/internal/bigfile/document"
)

func openOutputTestDocument(t *testing.T, data string) (string, *document.FileDocument) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := document.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = doc.Close() })
	return path, doc
}

func TestWriteSafeOutputRejectsOpenedSourceIdentity(t *testing.T) {
	source, doc := openOutputTestDocument(t, "source-data")
	producerCalled := false
	_, err := writeSafeOutput(doc, source, source, func(w io.Writer) error {
		producerCalled = true
		_, writeErr := w.Write([]byte("destroyed"))
		return writeErr
	})
	if !errors.Is(err, ErrOutputAliasesSource) {
		t.Fatalf("error = %v, want ErrOutputAliasesSource", err)
	}
	if producerCalled {
		t.Fatal("producer ran for source-alias destination")
	}
	got, readErr := os.ReadFile(source)
	if readErr != nil || string(got) != "source-data" {
		t.Fatalf("source changed: %q, %v", got, readErr)
	}
}

func TestWriteSafeOutputRejectsHardLinkAlias(t *testing.T) {
	source, doc := openOutputTestDocument(t, "source-data")
	alias := filepath.Join(filepath.Dir(source), "alias.txt")
	if err := os.Link(source, alias); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("hard links unavailable: %v", err)
		}
		t.Fatal(err)
	}
	_, err := writeSafeOutput(doc, source, alias, func(w io.Writer) error {
		_, writeErr := w.Write([]byte("destroyed"))
		return writeErr
	})
	if !errors.Is(err, ErrOutputAliasesSource) {
		t.Fatalf("error = %v, want ErrOutputAliasesSource", err)
	}
	got, readErr := os.ReadFile(source)
	if readErr != nil || string(got) != "source-data" {
		t.Fatalf("source changed: %q, %v", got, readErr)
	}
}

func TestWriteSafeOutputProducerFailurePreservesDestination(t *testing.T) {
	source, doc := openOutputTestDocument(t, "source-data")
	destination := filepath.Join(filepath.Dir(source), "output.txt")
	if err := os.WriteFile(destination, []byte("old-output"), 0o640); err != nil {
		t.Fatal(err)
	}
	wantErr := errors.New("injected producer failure")
	written, err := writeSafeOutput(doc, source, destination, func(w io.Writer) error {
		if _, err := w.Write([]byte("partial-new-output")); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want injected failure", err)
	}
	if written != int64(len("partial-new-output")) {
		t.Fatalf("written = %d", written)
	}
	got, readErr := os.ReadFile(destination)
	if readErr != nil || string(got) != "old-output" {
		t.Fatalf("destination changed: %q, %v", got, readErr)
	}
	temps, globErr := filepath.Glob(filepath.Join(filepath.Dir(source), ".novera-bigfile-*.tmp"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(temps) != 0 {
		t.Fatalf("partial temps remain: %v", temps)
	}
}

func TestWriteSafeOutputAtomicallyReplacesCompleteDestination(t *testing.T) {
	source, doc := openOutputTestDocument(t, "source-data")
	destination := filepath.Join(filepath.Dir(source), "output.txt")
	if err := os.WriteFile(destination, []byte("old-output"), 0o640); err != nil {
		t.Fatal(err)
	}
	written, err := writeSafeOutput(doc, source, destination, func(w io.Writer) error {
		_, err := w.Write([]byte("complete-new-output"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if written != int64(len("complete-new-output")) {
		t.Fatalf("written = %d", written)
	}
	got, readErr := os.ReadFile(destination)
	if readErr != nil || string(got) != "complete-new-output" {
		t.Fatalf("destination = %q, %v", got, readErr)
	}
}

func TestWriteSafeOutputRejectsAppearedOrChangedDestination(t *testing.T) {
	for _, existed := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing_%v", existed), func(t *testing.T) {
			source, doc := openOutputTestDocument(t, "source-data")
			destination := filepath.Join(filepath.Dir(source), "output.txt")
			if existed {
				if err := os.WriteFile(destination, []byte("approved"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := writeSafeOutput(doc, source, destination, func(w io.Writer) error {
				if err := os.WriteFile(destination, []byte("another writer"), 0o600); err != nil {
					return err
				}
				_, err := w.Write([]byte("new output"))
				return err
			})
			if !errors.Is(err, ErrOutputDestinationChanged) {
				t.Fatalf("destination conflict = %v", err)
			}
			got, err := os.ReadFile(destination)
			if err != nil || string(got) != "another writer" {
				t.Fatal("intervening destination was overwritten")
			}
		})
	}
}

func TestWriteSafeOutputUsesDestinationFromApproval(t *testing.T) {
	source, doc := openOutputTestDocument(t, "source-data")
	destination := filepath.Join(filepath.Dir(source), "output.txt")
	expected, err := captureOutputDestination(destination)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("intervening"), 0o600); err != nil {
		t.Fatal(err)
	}
	called := false
	_, err = writeSafeOutputValidatedContext(withOutputDestination(t.Context(), expected), doc, source, destination, func(io.Writer) error { called = true; return nil }, nil)
	if !errors.Is(err, ErrOutputDestinationChanged) || called {
		t.Fatalf("stale approval started producer: called=%v error=%v", called, err)
	}
}

func TestWriteSafeOutputRejectsReadOnlyBeforeProducer(t *testing.T) {
	source, doc := openOutputTestDocument(t, "source-data")
	destination := filepath.Join(filepath.Dir(source), "readonly.txt")
	if err := os.WriteFile(destination, []byte("approved"), 0o400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(destination, 0o600)
	called := false
	_, err := writeSafeOutput(doc, source, destination, func(io.Writer) error { called = true; return nil })
	if err == nil || called {
		t.Fatalf("readonly destination started producer: called=%v error=%v", called, err)
	}
}

func TestOutputDestinationRejectsOtherOpenSession(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := filepath.Join(t.TempDir(), "open.txt")
	if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewOutputDestination(path); err == nil {
		t.Fatal("open destination was approved")
	}
	alias := filepath.Join(filepath.Dir(path), "alias.txt")
	if err := os.Link(path, alias); err == nil {
		if _, err := s.reviewOutputDestination(alias); err == nil {
			t.Fatal("hard-link alias of an open destination was approved")
		}
	}
	if err := os.Remove(path); err == nil {
		if _, err := s.reviewOutputDestination(path); err == nil {
			t.Fatal("deleted-but-open destination path was approved")
		}
	}
	if err := s.CloseFile(meta.FileID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewOutputDestination(path); err != nil {
		t.Fatal(err)
	}
}
