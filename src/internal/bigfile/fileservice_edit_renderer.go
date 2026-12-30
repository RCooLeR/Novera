package bigfile

import (
	"errors"
	"strings"

	"novera/internal/bigfile/session"
)

// RetainedEdit exposes only the locator and revision of an in-memory edit.
type RetainedEdit struct {
	FileID    string `json:"fileId"`
	Path      string `json:"path"`
	Revision  string `json:"revision"`
	SavedCopy bool   `json:"savedCopy"`
}

// AttachRenderer is called before opening any views in a new main renderer.
// Repeated initialization by that renderer must not drop its own owners.
func (s *FileService) AttachRenderer(rendererID string) ([]RetainedEdit, error) {
	if len(rendererID) > 128 || strings.TrimSpace(rendererID) == "" {
		return nil, errors.New("a renderer identity is required")
	}
	if err := s.ensureServiceRunning(); err != nil {
		return nil, err
	}
	s.rendererMu.Lock()
	defer s.rendererMu.Unlock()
	if s.rendererID == rendererID {
		return s.RetainedEdits(), nil
	}
	releases, err := s.reg.ResetRenderer()
	if err != nil {
		return nil, err
	}
	s.rendererID = rendererID
	for _, release := range releases {
		handle, unblock, releaseErr := s.finishOwnerRelease(release)
		err = errors.Join(err, releaseErr)
		unblock()
		if handle != nil {
			// The registry tracks the detached handle and joins it at
			// shutdown. A slow descriptor close must not hold up startup.
			go handle.Finish()
		}
	}
	return s.RetainedEdits(), err
}

func (s *FileService) finishOwnerRelease(release session.Release) (*session.CloseHandle, func(), error) {
	id := release.ID()
	unblock := s.jobs().blockFile(id)
	s.cancelSearchRequestsForFile(id)
	s.jobs().cancelFile(id)
	handle, err := s.reg.FinishRelease(release, func(oldID, newID string) {
		s.editMu.Lock()
		delete(s.preparedEdits, oldID)
		s.preparedEdits[newID] = struct{}{}
		s.editMu.Unlock()
	})
	s.releasePreparedEdit(id)
	s.invalidateSQLSummary(id)
	s.csvCursors.invalidateFile(id)
	return handle, unblock, err
}

// RetainedEdits never opens a path or consults the original document.
func (s *FileService) RetainedEdits() []RetainedEdit {
	edits := []RetainedEdit{}
	for _, id := range s.reg.StagedIDs() {
		f, ok := s.reg.GetRecovery(id)
		if !ok {
			continue
		}
		if f.Edit.HasEdits() {
			edits = append(edits, RetainedEdit{FileID: id, Path: f.Path, Revision: f.Edit.RevisionToken(), SavedCopy: f.Edit.SavedCopy()})
		}
		f.Release()
	}
	return edits
}
