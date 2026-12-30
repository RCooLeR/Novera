package bigfile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func editRevisionForTest(service *FileService, id string) string {
	state, _ := service.GetStagingState(id)
	return state.Revision
}

func TestCopyRevisionAndResumeSurviveReopen(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := writeTempFile(t, "revision.txt", []byte("abc\nabc\n"))
	meta, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id := meta.FileID
	prepareEditSessionForTest(t, s, id)
	if _, err := s.StageEdit(id, 4, 3, "abXYZ", editRevisionForTest(s, id)); err != nil {
		t.Fatal(err)
	}
	check := func(saved bool, resume int64) {
		t.Helper()
		state, err := s.GetStagingState(id)
		if err != nil || state.EditCount < 1 || state.ResumeByte != resume || state.SavedCopy != saved {
			t.Fatalf("state = %+v, %v, want saved=%v resume=%d", state, err, saved, resume)
		}
		f, ok := s.reg.Get(id)
		if !ok {
			t.Fatal("missing file")
		}
		defer f.Release()
		if !f.HasStagedEdits() {
			t.Error("data tools cannot see the staged source difference")
		}
		var want []string
		if !saved {
			want = []string{path}
		}
		if paths := UnsavedEditPaths(s); !slices.Equal(paths, want) {
			t.Fatalf("unsaved = %v, want %v", paths, want)
		}
	}
	reopened, err := s.OpenFile(path)
	if err != nil || reopened.FileID != id {
		t.Fatalf("reopen = %+v, %v", reopened, err)
	}
	check(false, 6)
	if _, err := s.saveCopy(id, filepath.Join(t.TempDir(), "saved.txt")); err != nil {
		t.Fatal(err)
	}
	check(true, 6)
	if _, err := s.StageEdit(id, 0, 1, "A", editRevisionForTest(s, id)); err != nil {
		t.Fatal(err)
	}
	check(false, 0)
	if _, err := s.saveCopy(id, filepath.Join(t.TempDir(), "next.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RefreshFile(id); err != nil {
		t.Fatal(err)
	}
	if state, err := s.GetStagingState(id); err != nil || state.EditCount != 0 || state.SavedCopy {
		t.Fatalf("after refresh = %+v, %v", state, err)
	}
}

func TestCancelSaveDuringFinalVerificationPreservesEdits(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := writeTempFile(t, "cancel.txt", []byte("one"))
	meta, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id := meta.FileID
	prepareEditSessionForTest(t, s, id)
	if _, err := s.StageEdit(id, 0, 3, "second", editRevisionForTest(s, id)); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "copy.txt")
	var cancelled bool
	var written int64
	s.jobs().emit = func(name string, value any) {
		if name != "bigfile:job-progress" {
			return
		}
		job := value.(map[string]any)
		n := job["completed"].(int64)
		if job["fileId"] != id || job["total"] != int64(12) || n < written {
			t.Errorf("bad progress = %+v", job)
		}
		written = n
		if job["note"] == "revalidating source" {
			if !slices.Equal(UnsavedEditPaths(s), []string{path}) {
				t.Error("pending copy reported as saved before publication")
			}
			cancelled = s.CancelJob(job["id"].(string)) == nil
		}
	}
	if _, err := s.saveCopy(id, dest); !errors.Is(err, ErrJobCancelled) || !cancelled || written != 9 {
		t.Fatalf("save error = %v, cancelled = %v, completed = %d", err, cancelled, written)
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copy unexpectedly published: %v", err)
	}
	if state, err := s.GetStagingState(id); err != nil || state.EditCount != 1 || state.SavedCopy {
		t.Fatalf("after cancel = %+v, %v", state, err)
	}
}

func TestStagedPreviewPreservesRuneBoundaries(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	meta, err := s.OpenFile(writeTempFile(t, "runes.txt", []byte("é\n")))
	if err != nil {
		t.Fatal(err)
	}
	prepareEditSessionForTest(t, s, meta.FileID)
	if _, err := s.StageEdit(meta.FileID, 0, 2, "è"+strings.Repeat("x", stagedPreviewBytes-3)+"😀", editRevisionForTest(s, meta.FileID)); err != nil {
		t.Fatal(err)
	}
	edits, err := s.GetStagedEdits(meta.FileID)
	if err != nil || len(edits) != 1 || edits[0].Old != "é" || !strings.HasPrefix(edits[0].New, "è") || !utf8.ValidString(edits[0].New) {
		t.Fatalf("previews = %+v, %v", edits, err)
	}
}

func TestStagedEditAndDiffWindowsAdvanceAcrossSplitRunes(t *testing.T) {
	const original = "ok\nаабвгдеёжзи\n"
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	meta, err := s.OpenFile(writeTempFile(t, "split.txt", []byte(original)))
	if err != nil {
		t.Fatal(err)
	}
	id := meta.FileID
	prepareEditSessionForTest(t, s, id)
	if _, err := s.StageEdit(id, 0, 1, "O", editRevisionForTest(s, id)); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{4, 5, 6, 7} {
		var got strings.Builder
		for pos := int64(0); pos < int64(len(original)); {
			page, err := s.GetEditWindow(id, pos, size)
			if err != nil || page.StartByte != pos || page.NextByte <= pos || len(page.Text) > size {
				t.Fatalf("edit page at %d, size %d: %+v, %v", pos, size, page, err)
			}
			diff, err := s.GetDiffWindow(id, pos, size)
			if err != nil || diff.Edited != page.Text || diff.NextByte != page.NextByte {
				t.Fatalf("diff page at %d, size %d: %+v, %v", pos, size, diff, err)
			}
			got.WriteString(page.Text)
			pos = page.NextByte
		}
		if got.String() != "O"+original[1:] {
			t.Fatalf("reassembled with %d bytes = %q", size, got.String())
		}
	}
}

func TestDiffWindowRetainsDeletionsAtPageEdges(t *testing.T) {
	const original = "abc\nDEF\nghijklmnop\n"
	for _, test := range []struct {
		name       string
		start, end int
	}{
		{"leading", 0, 2},
		{"between pages", 4, 8},
		{"trailing", len(original) - 3, len(original)},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := NewFileService()
			t.Cleanup(func() { _ = s.ServiceShutdown() })
			meta, err := s.OpenFile(writeTempFile(t, "edges.txt", []byte(original)))
			if err != nil {
				t.Fatal(err)
			}
			prepareEditSessionForTest(t, s, meta.FileID)
			if _, err := s.StageEdit(meta.FileID, int64(test.start), int64(test.end-test.start), "", editRevisionForTest(s, meta.FileID)); err != nil {
				t.Fatal(err)
			}
			var before, after strings.Builder
			for pos := int64(0); ; {
				page, err := s.GetDiffWindow(meta.FileID, pos, 8)
				if err != nil || page.StartByte != pos || page.NextByte <= pos || len(page.Original) > 8 || len(page.Edited) > 8 {
					t.Fatalf("diff at %d = %+v, %v", pos, page, err)
				}
				before.WriteString(page.Original)
				after.WriteString(page.Edited)
				if page.AtEOF {
					break
				}
				pos = page.NextByte
			}
			if before.String() != original || after.String() != original[:test.start]+original[test.end:] {
				t.Fatalf("diff = %q -> %q", before.String(), after.String())
			}
		})
	}
}
