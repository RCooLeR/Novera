package bigfile

import (
	"fmt"

	"novera/internal/bigfile/manualedit"
)

// GetStagedEditRecovery returns one bounded page of replacement text even if
// the source changed. Pass an empty revision and zero positions to begin.
// This route may only inspect staged memory, never source bytes or previews.
func (s *FileService) GetStagedEditRecovery(fileID, revision string, index, offset int) (manualedit.StagedEditRecoveryPage, error) {
	f, ok := s.reg.GetEdit(fileID)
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
