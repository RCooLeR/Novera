package bigfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStagedEditRecoveryAfterExternalChange(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := writeTempFile(t, "source.txt", []byte("abc\ndef\n"))
	meta, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id := meta.FileID
	prepareEditSessionForTest(t, s, id)
	if _, err := s.StageEdit(id, 4, 3, "d🙂f", editRevisionForTest(s, id)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("different bytes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := s.GetStagedEditRecovery(id, "", 0, 0)
	if err != nil || page.Text != "🙂" || page.SourceStart != "5" || page.SourceEnd != "6" || page.Count != 1 {
		t.Fatalf("staged page = %+v, %v", page, err)
	}
	out := filepath.Join(t.TempDir(), "copy.txt")
	if _, err := s.saveCopy(id, out); err == nil {
		t.Fatalf("save with changed source returned %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("unexpected output after rejected save, stat = %v", err)
	}
	if state, err := s.GetStagingState(id); err != nil || state.EditCount != 1 || state.SavedCopy {
		t.Fatalf("staging changed = %+v, %v", state, err)
	}
}

func TestStagedEditRecoveryRejectsReusedRevision(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := writeTempFile(t, "repeat.txt", []byte("abc\n"))
	meta, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id := meta.FileID
	prepareEditSessionForTest(t, s, id)
	if _, err := s.StageEdit(id, 0, 1, "X", editRevisionForTest(s, id)); err != nil {
		t.Fatal(err)
	}
	page, err := s.GetStagedEditRecovery(id, "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DiscardEdits(id, editRevisionForTest(s, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetStagedEditRecovery(id, page.Revision, 0, 0); err == nil {
		t.Fatal("accepted a discarded session")
	}
	prepareEditSessionForTest(t, s, id)
	if _, err := s.StageEdit(id, 0, 1, "Y", editRevisionForTest(s, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetStagedEditRecovery(id, page.Revision, 0, 0); err == nil {
		t.Fatal("accepted a page cursor from the prior session")
	}
}
