package bigfile

import (
	"fmt"

	"novera/internal/bigfile/manualedit"
)

// MapOriginalOffset translates the visible source anchor into the edited
// coordinate space of the same prepared revision.
func (s *FileService) MapOriginalOffset(fileID string, originalByte int64, revision string) (int64, error) {
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return 0, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if revision == "" || revision != f.Edit.RevisionToken() {
		return 0, ErrStagedVersionChanged
	}
	if !f.Edit.MatchesSourceGeneration(f.Path, f.Generation) {
		return 0, manualedit.ErrSessionGenerationChanged
	}
	mapped, ok := f.Edit.MapOriginalOffset(originalByte)
	if !ok {
		return 0, ErrDiffCoordinateMapping
	}
	return mapped, nil
}

// GetStagedEditRecovery returns one bounded page of replacement text even if
// the source changed. Pass an empty revision and zero positions to begin.
// This route may only inspect staged memory, never source bytes or previews.
func (s *FileService) GetStagedEditRecovery(fileID, revision string, index, offset int) (manualedit.StagedEditRecoveryPage, error) {
	f, ok := s.reg.GetRecovery(fileID)
	if !ok {
		return manualedit.StagedEditRecoveryPage{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if f.Edit == nil || !s.hasPreparedEdit(fileID) {
		return manualedit.StagedEditRecoveryPage{}, ErrEditPreparationRequired
	}
	if !f.Edit.MatchesSourceGeneration(f.Path, f.Generation) {
		return manualedit.StagedEditRecoveryPage{}, manualedit.ErrSessionGenerationChanged
	}
	return f.Edit.RecoveryPage(revision, index, offset)
}
