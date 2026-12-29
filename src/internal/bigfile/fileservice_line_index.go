package bigfile

import (
	"context"
	"errors"
	"fmt"
)

// BuildLineIndex runs a cancellable scan only for a deferred or failed
// document generation. The resulting index stays in memory.
func (s *FileService) BuildLineIndex(fileID string, generation uint64) error {
	f, ok := s.reg.Get(fileID)
	if !ok {
		return fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if f.Generation != generation {
		return documentGenerationMismatchError(generation, f.Generation)
	}
	total := f.Doc.Size()
	_, err := s.runServiceJob(jobSpec{
		Title: "Build line index", Kind: "line-index", FileID: fileID, Total: total,
	}, func(ctx context.Context, report func(int64, int64, string)) (struct{}, error) {
		progress := newSourceFingerprintProgressReporter(total, func(done, size int64) {
			report(done, size, "scanning source")
		})
		err := f.Doc.ScanLineIndex(ctx, progress.report, func(install func() error) error {
			id, ok := serviceJobID(ctx)
			if !ok {
				return errors.New("index job identity is unavailable")
			}
			var installErr error
			if !s.jobs().commit(id, func() bool {
				installErr = install()
				return installErr == nil
			}) && installErr == nil {
				return ErrJobCancelled
			}
			return installErr
		})
		return struct{}{}, err
	})
	return err
}
