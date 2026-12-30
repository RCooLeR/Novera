package bigfile

import (
	"errors"
	"os"
	"testing"

	"novera/internal/bigfile/manualedit"
)

func preparedRendererFile(t *testing.T) (*FileService, string, string) {
	t.Helper()
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	if _, err := s.AttachRenderer("first"); err != nil {
		t.Fatal(err)
	}
	path := writeTempFile(t, "source.txt", []byte("alpha\n"))
	meta, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	prepareEditSessionForTest(t, s, meta.FileID)
	return s, path, meta.FileID
}

func TestAttachRendererReleasesCleanOwners(t *testing.T) {
	s, path, id := preparedRendererFile(t)
	previous := s.reg.RendererEpoch()
	if _, err := s.OpenFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AttachRenderer("first"); err != nil || !s.hasPreparedEdit(id) {
		t.Fatalf("same renderer lost session: %v", err)
	}
	if err := os.WriteFile(path, []byte("longer\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if items, err := s.AttachRenderer("second"); err != nil || len(items) != 0 || s.hasPreparedEdit(id) {
		t.Fatalf("clean owner retained: %+v, %v", items, err)
	}
	if _, err := s.openDialogFile(path, previous); err == nil {
		t.Fatal("stale native dialog obtained a new renderer owner")
	}
	if m, err := s.OpenFile(path); err != nil || m.FileID == id || m.Size != 7 {
		t.Fatalf("fresh open: %+v, %v", m, err)
	}
}

func TestAttachRendererRetainsRecoveryOnly(t *testing.T) {
	for _, change := range []string{"append", "missing", "replaced"} {
		t.Run(change, func(t *testing.T) {
			s, path, id := preparedRendererFile(t)
			initial := editRevisionForTest(s, id)
			state, err := s.StageEdit(id, 0, 1, "XY", initial)
			if err != nil {
				t.Fatal(err)
			}
			if change != "append" {
				if err := os.Rename(path, path+".old"); err != nil {
					t.Skipf("open descriptor cannot be renamed: %v", err)
				}
			}
			if change != "missing" {
				if err := os.WriteFile(path, []byte("alpha\nnew\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			items, err := s.AttachRenderer("second")
			if err != nil || len(items) != 1 || items[0].Path != path || items[0].Revision != state.Revision {
				t.Fatalf("retained: %+v, %v", items, err)
			}
			next := items[0].FileID
			if next == id || s.CloseFile(id) == nil || s.hasPreparedEdit(id) {
				t.Fatal("stale owner remained attached")
			}
			if _, err := s.GetWindow(next, 0, 0); err == nil {
				t.Fatal("orphan allowed document reads")
			}
			if _, err := s.DiscardEdits(next, initial); !errors.Is(err, ErrStagedVersionChanged) {
				t.Fatalf("stale discard: %v", err)
			}
			if m, err := s.OpenFile(path); change == "replaced" {
				if err != nil || m.FileID == next {
					t.Fatalf("replacement: %+v, %v", m, err)
				}
			} else if err == nil {
				t.Fatal("changed or missing source adopted")
			}
			page, err := s.GetStagedEditRecovery(next, state.Revision, 0, 0)
			if err != nil || page.Text != "XY" {
				t.Fatalf("recovery: %+v, %v", page, err)
			}
			if _, err := s.DiscardEdits(next, page.Revision); err != nil || s.hasPreparedEdit(next) || len(s.RetainedEdits()) != 0 {
				t.Fatalf("discard: %v", err)
			}
			if change == "append" {
				if _, err := s.OpenFile(path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRetainedEditCloseWaitsForStageAndAllowsAdoption(t *testing.T) {
	s, path, id := preparedRendererFile(t)
	f, ok := s.reg.GetEdit(id)
	if !ok {
		t.Fatal("no edit lease")
	}
	defer f.Release()
	closed := make(chan error, 1)
	go func() { closed <- s.CloseFile(id) }()
	waitForFileJobBlock(t, s, id)
	if err := f.Edit.ApplyStagedEdit(manualedit.Edit{End: 1, Text: []byte("X")}); err != nil {
		t.Fatal(err)
	}
	f.Release()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	items := s.RetainedEdits()
	m, err := s.OpenFile(path)
	if err != nil || len(items) != 1 || m.FileID != items[0].FileID || m.FileID == id {
		t.Fatalf("adoption: %+v, %+v, %v", items, m, err)
	}
	if _, err := s.StageEdit(m.FileID, 0, 1, "Y", items[0].Revision); err != nil {
		t.Fatal(err)
	}
}

func TestSharedEditWindowRejectsStaleRevision(t *testing.T) {
	s, path, id := preparedRendererFile(t)
	second, err := s.OpenFile(path)
	if err != nil || second.FileID != id {
		t.Fatalf("shared session: %+v, %v", second, err)
	}
	window, err := s.GetEditWindow(id, 0, 0)
	if err != nil || window.Revision == "" {
		t.Fatalf("prepared window: %+v, %v", window, err)
	}
	state, err := s.StageEdit(id, 0, 0, "xyz", window.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StageEdit(second.FileID, 1, 1, "X", window.Revision); !errors.Is(err, ErrStagedVersionChanged) {
		t.Fatalf("stale stage: %v", err)
	}
	if _, err := s.MapOriginalOffset(id, 1, window.Revision); !errors.Is(err, ErrStagedVersionChanged) {
		t.Fatalf("stale mapping: %v", err)
	}
	if offset, err := s.MapOriginalOffset(id, 1, state.Revision); err != nil || offset != 4 {
		t.Fatalf("mapped offset: %d, %v", offset, err)
	}
	if _, err := s.DiscardEdits(id, state.Revision); err != nil {
		t.Fatal(err)
	}
	prepareEditSessionForTest(t, s, id)
	if _, err := s.StageEdit(id, 1, 1, "X", window.Revision); !errors.Is(err, ErrStagedVersionChanged) {
		t.Fatalf("reused revision: %v", err)
	}
}
