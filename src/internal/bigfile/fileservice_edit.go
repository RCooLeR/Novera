package bigfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"

	"novera/internal/bigfile/manualedit"
	"novera/internal/bigfile/session"
	"novera/internal/nativedialog"
)

// StagedEdit is one pending edit, anchored to the original source, with short
// before/after previews for the diff panel.
type StagedEdit struct {
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	Line  int64  `json:"line"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

const stagedPreviewBytes = 240
const maxPreviewVerificationBytes = 64 << 20
const maxPreparedEditSessions = 4

var (
	ErrInPlaceSaveDisabled     = errors.New("in-place save is disabled; use Save as copy")
	ErrEditPreparationRequired = errors.New("large-file editing must be prepared before staging changes")
	ErrStagedVersionChanged    = errors.New("the staged version changed. Reload the edit window before continuing")
	ErrPreparedEditLimit       = errors.New("prepared edit session limit reached")
	ErrEditSessionDirty        = errors.New("cannot release an edit session with staged changes")
	ErrEditRequestTooLarge     = errors.New("edit request exceeds the bounded bridge limit")
	ErrFileNotEditable         = errors.New("file is not byte-exact editable UTF-8/LF text")
	ErrSaveCopyStateChanged    = errors.New("staged edits changed after save-copy approval")
	ErrDiffCoordinateMapping   = errors.New("diff window cannot map edited offsets to source offsets")
)

// UnsavedEditPaths lists open files with unsaved staged revisions for the
// native close check. Unsent textarea edits remain the renderer's responsibility.
func UnsavedEditPaths(service *FileService) []string {
	if service == nil || service.reg == nil {
		return nil
	}
	return service.reg.UnsavedEditPaths()
}

var saveCopySaveDialog = func(name string) (string, error) {
	return nativedialog.Selection(application.Get().Dialog.SaveFile().
		SetFilename(name).
		SetMessage("Save edited copy as").
		PromptForSingleSelection())
}

// GetStagedEdits returns the pending edits (source-anchored) for the diff panel.
func (s *FileService) GetStagedEdits(fileID string) ([]StagedEdit, error) {
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return nil, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if f.Edit == nil || !f.Edit.HasEdits() {
		return nil, nil
	}
	reader, err := f.Edit.VerifiedSourceReader(context.Background())
	if err != nil {
		return nil, err
	}
	verified, ok := reader.(*verifiedDocumentReader)
	if !ok {
		return nil, manualedit.ErrSessionSourceUnbound
	}
	// Account for actual verified blocks, not the tiny requested slices.
	// Fail the complete listing explicitly instead of silently omitting edits.
	verified.previewBudget = maxPreviewVerificationBytes
	edits := f.Edit.SourceMappedActiveEdits()
	out := make([]StagedEdit, 0, len(edits))
	for _, e := range edits {
		oldEnd := e.End
		if oldEnd > e.Start+stagedPreviewBytes {
			oldEnd = e.Start + stagedPreviewBytes
		}
		oldBytes := make([]byte, oldEnd-e.Start)
		if _, err := io.ReadFull(io.NewSectionReader(verified, e.Start, int64(len(oldBytes))), oldBytes); err != nil {
			return nil, err
		}
		line, _ := f.Doc.ApproxOffsetToLine(e.Start)
		out = append(out, StagedEdit{
			Start: e.Start,
			End:   e.End,
			Line:  line,
			Old:   truncateBytes(oldBytes, stagedPreviewBytes),
			New:   truncateBytes(e.Text, stagedPreviewBytes),
		})
	}
	return out, nil
}

func (s *FileService) hasPreparedEdit(fileID string) bool {
	s.editMu.Lock()
	_, ok := s.preparedEdits[fileID]
	s.editMu.Unlock()
	return ok
}

func (s *FileService) reservePreparedEdit(fileID string) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	if s.preparedEdits == nil {
		s.preparedEdits = make(map[string]struct{})
	}
	if _, ok := s.preparedEdits[fileID]; ok {
		return nil
	}
	if len(s.preparedEdits) >= maxPreparedEditSessions {
		return fmt.Errorf("%w (%d)", ErrPreparedEditLimit, maxPreparedEditSessions)
	}
	s.preparedEdits[fileID] = struct{}{}
	return nil
}

func (s *FileService) releasePreparedEdit(fileID string) {
	s.editMu.Lock()
	delete(s.preparedEdits, fileID)
	s.editMu.Unlock()
}

// PrepareEditSession performs the one exact full-source fingerprint as a
// cancellable, progress-reporting job before the frontend enables edit mode.
// StageEdit never performs this whole-file pass.
func (s *FileService) PrepareEditSession(fileID string) (StagingState, error) {
	if err := s.ensureServiceRunning(); err != nil {
		return StagingState{}, err
	}
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return StagingState{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if err := requireEditableFile(f); err != nil {
		return StagingState{}, err
	}
	if f.Edit != nil {
		if !s.hasPreparedEdit(fileID) || !f.Edit.MatchesSourceGeneration(f.Path, f.Generation) {
			return StagingState{}, ErrEditPreparationRequired
		}
		return stagingState(f), nil
	}
	if s.hasPreparedEdit(fileID) {
		s.releasePreparedEdit(fileID)
	}
	if err := s.reservePreparedEdit(fileID); err != nil {
		return StagingState{}, err
	}
	keepReservation := false
	defer func() {
		if !keepReservation {
			s.releasePreparedEdit(fileID)
		}
	}()

	state, err := s.runServiceJob(jobSpec{
		Title:  "Prepare editing",
		Kind:   jobKindSourceVerification,
		FileID: fileID,
		Total:  f.Doc.Size(),
	}, func(ctx context.Context, report func(int64, int64, string)) (StagingState, error) {
		candidate, err := captureExactEditSession(ctx, f, func(completed, total int64) {
			report(completed, total, "verifying source bytes")
		})
		if err != nil {
			return StagingState{}, err
		}
		if err := ctx.Err(); err != nil {
			return StagingState{}, err
		}
		jobID, ok := serviceJobID(ctx)
		if !ok {
			return StagingState{}, errors.New("prepare-edit job identity is unavailable")
		}
		var installErr error
		installed := s.jobs().commit(jobID, func() bool {
			_, installErr = f.InstallEditSession(candidate)
			return installErr == nil
		})
		if installErr != nil {
			return StagingState{}, installErr
		}
		if !installed {
			if err := ctx.Err(); err != nil {
				return StagingState{}, err
			}
			return StagingState{}, ErrJobCancelled
		}
		return stagingState(f), nil
	})
	if err != nil {
		return StagingState{}, err
	}
	keepReservation = true
	return state, nil
}

// ReleaseCleanEditSession drops the retained exact fingerprint only when no
// staged edits exist. Dirty state is never discarded implicitly.
func (s *FileService) ReleaseCleanEditSession(fileID string) (StagingState, error) {
	if err := s.ensureServiceRunning(); err != nil {
		return StagingState{}, err
	}
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return StagingState{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if f.Edit.HasEdits() && !f.Edit.SavedCopy() {
		return stagingState(f), ErrEditSessionDirty
	}
	f.ResetEdits()
	s.releasePreparedEdit(fileID)
	return stagingState(f), nil
}

// SaveCopyViaDialog shows a native save dialog and writes the edited copy there.
// A cancelled dialog returns an empty SaveResult (Mode == "") with nil error.
func (s *FileService) SaveCopyViaDialog(fileID string) (SaveResult, error) {
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return SaveResult{}, fmt.Errorf("unknown file id %q", fileID)
	}
	approval, err := captureSaveCopyApproval(f)
	f.Release()
	if err != nil {
		return SaveResult{}, err
	}
	name := filepath.Base(f.Path)
	ext := filepath.Ext(name)
	dst, err := saveCopySaveDialog(strings.TrimSuffix(name, ext) + "-edited" + ext)
	if err != nil {
		return SaveResult{}, err
	}
	if strings.TrimSpace(dst) == "" {
		return SaveResult{}, nil // cancelled
	}
	approval.destination, err = s.reviewOutputDestination(dst)
	if err != nil {
		return SaveResult{}, err
	}
	return s.saveCopyApproved(fileID, dst, approval)
}

type saveCopyApproval struct {
	generation  uint64
	edit        *manualedit.Session
	revision    uint64
	destination *outputDestination
}

func captureSaveCopyApproval(file *session.File) (saveCopyApproval, error) {
	if file == nil || file.Edit == nil || !file.Edit.HasEdits() {
		return saveCopyApproval{}, errors.New("no staged edits")
	}
	return saveCopyApproval{
		generation: file.Generation,
		edit:       file.Edit,
		revision:   file.Edit.Revision(),
	}, nil
}

func (approval saveCopyApproval) matches(file *session.File) bool {
	return file != nil && approval.generation != 0 && approval.edit != nil &&
		file.Generation == approval.generation && file.Edit == approval.edit &&
		file.Edit.HasEdits() && file.Edit.Revision() == approval.revision
}

func truncateBytes(b []byte, max int) string {
	b = b[:min(len(b), max)]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}

const editWindowBytes = 1 << 20 // 1 MiB editable window budget

// StagingState summarizes pending edits and which save modes are available.
type StagingState struct {
	Revision         string `json:"revision"`
	EditCount        int    `json:"editCount"`
	SavedCopy        bool   `json:"savedCopy"`
	ResumeByte       int64  `json:"resumeByte"`
	OriginalSize     int64  `json:"originalSize"`
	EditedSize       int64  `json:"editedSize"`
	NetDelta         int64  `json:"netDelta"`
	LengthPreserving bool   `json:"lengthPreserving"`
	InPlaceEligible  bool   `json:"inPlaceEligible"`
}

// SaveResult describes a completed save.
type SaveResult struct {
	Mode         string `json:"mode"` // "patch" | "copy"
	BytesWritten int64  `json:"bytesWritten"`
	OutputPath   string `json:"outputPath"`
}

// editableEncoding reports whether a file can be edited in v1: byte-exact
// round-tripping is only guaranteed for UTF-8/ASCII with LF line endings.
func editableEncoding(encoding, lineEnding string) bool {
	enc := strings.ToLower(strings.TrimSpace(encoding))
	utf8ish := enc == "utf-8" || enc == "utf8" || enc == "ascii" || enc == ""
	le := strings.ToLower(strings.TrimSpace(lineEnding))
	return utf8ish && (le == "lf" || le == "none" || le == "unknown" || le == "")
}

// StageEdit reconciles the window [startByte, startByte+origLen) with newText.
// It trims the common prefix/suffix so only the genuinely changed bytes are
// staged, keeping the diff granular and in-place patches minimal.
func (s *FileService) StageEdit(fileID string, startByte int64, origLen int64, newText, revision string) (StagingState, error) {
	if err := validateStageEditRequest(startByte, origLen, newText); err != nil {
		return StagingState{}, err
	}
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return StagingState{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if err := requireEditableFile(f); err != nil {
		return StagingState{}, err
	}
	endByte, ok := checkedRangeEnd(startByte, origLen)
	if !ok {
		return StagingState{}, errors.New("edit range is invalid")
	}
	sess := f.Edit
	if sess == nil || !s.hasPreparedEdit(fileID) {
		return StagingState{}, ErrEditPreparationRequired
	}
	if !sess.MatchesSourceGeneration(f.Path, f.Generation) {
		return StagingState{}, manualedit.ErrSessionGenerationChanged
	}
	if revision == "" || revision != sess.RevisionToken() {
		return StagingState{}, ErrStagedVersionChanged
	}
	if endByte > sess.Size() {
		return StagingState{}, errors.New("edit range is outside the staged document")
	}
	oldBytes, err := sess.ReadRangeContext(context.Background(), startByte, endByte, int64(maxEditWindowBytes))
	if err != nil {
		return StagingState{}, err
	}
	if bytes.IndexByte(oldBytes, '\r') >= 0 {
		return StagingState{}, fmt.Errorf("%w: edited range contains CR or CRLF", ErrFileNotEditable)
	}
	if bytes.IndexByte(oldBytes, 0) >= 0 || !utf8.Valid(oldBytes) {
		return StagingState{}, fmt.Errorf("%w: edited range is not valid UTF-8 text", ErrFileNotEditable)
	}
	newBytes := []byte(newText)

	// Trim the common prefix and suffix so only genuinely changed bytes become
	// part of the current staged replacement.
	pre := 0
	for pre < len(oldBytes) && pre < len(newBytes) && oldBytes[pre] == newBytes[pre] {
		pre++
	}
	// Two different runes may have a byte prefix or suffix in common.
	// Preserve whole UTF-8 characters in both sides of staged previews.
	for pre > 0 && pre < len(oldBytes) && !utf8.RuneStart(oldBytes[pre]) {
		pre--
	}
	suf := 0
	for suf < len(oldBytes)-pre && suf < len(newBytes)-pre &&
		oldBytes[len(oldBytes)-1-suf] == newBytes[len(newBytes)-1-suf] {
		suf++
	}
	for suf > 0 && !utf8.RuneStart(oldBytes[len(oldBytes)-suf]) {
		suf--
	}

	editStart := startByte + int64(pre)
	editEnd := startByte + int64(len(oldBytes)-suf)
	editText := newBytes[pre : len(newBytes)-suf]
	if editEnd == editStart && len(editText) == 0 {
		return stagingState(f), nil
	}
	if err := sess.ApplyStagedEdit(manualedit.Edit{Start: editStart, End: editEnd, Text: editText}); err != nil {
		return StagingState{}, err
	}
	return stagingState(f), nil
}

// DiscardEdits drops all staged edits.
func (s *FileService) DiscardEdits(fileID, revision string) (StagingState, error) {
	// GetEdit serializes discard with StageEdit for this file alone. Do not
	// make unrelated tabs wait behind a save or preparation on this session.
	f, ok := s.reg.GetRecovery(fileID)
	if !ok {
		return StagingState{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if revision != f.Edit.RevisionToken() {
		return StagingState{}, ErrStagedVersionChanged
	}
	if f.Edit != nil {
		if err := f.Edit.DiscardEdits(); err != nil {
			return StagingState{}, err
		}
	}
	f.ResetEdits()
	s.releasePreparedEdit(fileID)
	state := stagingState(f)
	f.Release()
	if h := s.reg.CloseDiscarded(fileID); h != nil {
		return state, h.Finish()
	}
	return state, nil
}

// GetStagingState reports current pending-edit status.
func (s *FileService) GetStagingState(fileID string) (StagingState, error) {
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return StagingState{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	return stagingState(f), nil
}

// saveCopy writes the edited file to dstPath via the streaming copy-through
// pipeline (source untouched; staged edits remain).
func (s *FileService) saveCopy(fileID string, dstPath string) (SaveResult, error) {
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return SaveResult{}, fmt.Errorf("unknown file id %q", fileID)
	}
	approval, err := captureSaveCopyApproval(f)
	f.Release()
	if err != nil {
		return SaveResult{}, err
	}
	return s.saveCopyApproved(fileID, dstPath, approval)
}

func (s *FileService) saveCopyApproved(fileID string, dstPath string, approval saveCopyApproval) (SaveResult, error) {
	f, ok := s.reg.GetEdit(fileID)
	if !ok {
		return SaveResult{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	sourceInfo, err := f.Doc.OpenedFileInfo()
	if err != nil {
		return SaveResult{}, err
	}
	if err := rejectServiceOutputAlias(f.Path, sourceInfo, dstPath); err != nil {
		return SaveResult{}, err
	}
	if approval.destination == nil {
		var err error
		approval.destination, err = s.reviewOutputDestination(dstPath)
		if err != nil {
			return SaveResult{}, err
		}
	}
	if err := approval.destination.validate(); err != nil {
		return SaveResult{}, err
	}
	if !approval.matches(f) {
		return SaveResult{}, ErrSaveCopyStateChanged
	}
	if !f.Edit.MatchesSourceGeneration(f.Path, f.Generation) {
		return SaveResult{}, manualedit.ErrSessionGenerationChanged
	}
	// Account for all three bounded passes. Per-pass counters alone would
	// stall after the first pass because job progress is monotonic.
	sourceBytes, copyBytes := f.Edit.OriginalSize(), f.Edit.Size()
	total := sourceBytes + copyBytes + sourceBytes
	bytesWritten, err := s.runServiceJob(jobSpec{
		Title: "Save edited copy", Kind: jobKindTransform, FileID: fileID, Total: total,
	}, func(ctx context.Context, report func(int64, int64, string)) (int64, error) {
		ctx = withOutputDestination(ctx, approval.destination)
		report(0, total, "verifying source")
		if err := f.Edit.ValidateSourceContext(ctx, func(completed, _ int64) {
			report(completed, total, "verifying prepared source")
		}); err != nil {
			return 0, err
		}
		return writeSafeOutputValidatedContext(ctx, f.Doc, f.Path, dstPath, func(dst io.Writer) error {
			report(sourceBytes, total, "writing copy")
			copyProgress := newSourceFingerprintProgressReporter(copyBytes, func(completed, _ int64) {
				report(sourceBytes+completed, total, "writing copy")
			})
			_, err := f.Edit.WriteBoundTo(ctx, dst, func(p manualedit.Progress) {
				copyProgress.report(p.BytesWritten)
			})
			return err
		}, func(validateCtx context.Context) error {
			report(sourceBytes+copyBytes, total, "revalidating source")
			return f.Edit.ValidateSourceContext(validateCtx, func(completed, _ int64) {
				report(sourceBytes+copyBytes+completed, total, "revalidating source")
			})
		})
	})
	if err != nil {
		return SaveResult{}, err
	}
	f.Edit.MarkCopySaved()
	return SaveResult{Mode: "copy", BytesWritten: bytesWritten, OutputPath: dstPath}, nil
}

func validateStageEditRequest(startByte int64, origLen int64, newText string) error {
	if startByte < 0 || origLen < 0 || origLen > int64(maxEditWindowBytes) || startByte > math.MaxInt64-origLen {
		return fmt.Errorf("%w: invalid range start=%d length=%d", ErrEditRequestTooLarge, startByte, origLen)
	}
	if len(newText) > maxEditWindowBytes {
		return fmt.Errorf("%w: edited text %d > %d bytes", ErrEditRequestTooLarge, len(newText), maxEditWindowBytes)
	}
	if strings.ContainsRune(newText, '\r') {
		return fmt.Errorf("%w: edited text contains CR or CRLF", ErrFileNotEditable)
	}
	if strings.ContainsRune(newText, 0) || !utf8.ValidString(newText) {
		return fmt.Errorf("%w: edited text is not valid UTF-8 text", ErrFileNotEditable)
	}
	return nil
}

func requireEditableFile(file *session.File) error {
	if file == nil || file.Doc == nil {
		return ErrFileNotEditable
	}
	metadata := file.Doc.Metadata()
	if metadata.EncodingOverride != "" {
		return errViewerEncodingOverride
	}
	if metadata.Binary || metadata.EncodingRequiresConfirmation || !editableEncoding(metadata.Encoding, metadata.LineEnding) {
		return ErrFileNotEditable
	}
	return nil
}

// SavePatch is retained as an RPC compatibility boundary but fails closed.
// Source mutation remains unavailable; callers must save a separate copy.
func (s *FileService) SavePatch(fileID string) (SaveResult, error) {
	_ = s
	_ = fileID
	return SaveResult{}, ErrInPlaceSaveDisabled
}

func stagingState(f *session.File) StagingState {
	if f.Edit == nil || !f.Edit.HasEdits() {
		size := f.Doc.Size()
		return StagingState{Revision: f.Edit.RevisionToken(), OriginalSize: size, EditedSize: size}
	}
	orig := f.Edit.OriginalSize()
	edited := f.Edit.Size()
	net := edited - orig
	lengthPreserving := net == 0
	return StagingState{
		Revision:         f.Edit.RevisionToken(),
		EditCount:        f.Edit.EditCount(),
		SavedCopy:        f.Edit.SavedCopy(),
		ResumeByte:       f.Edit.ResumeByte(),
		OriginalSize:     orig,
		EditedSize:       edited,
		NetDelta:         net,
		LengthPreserving: lengthPreserving,
		InPlaceEligible:  false,
	}
}
