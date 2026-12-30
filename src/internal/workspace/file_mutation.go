package workspace

import (
	"errors"
	"os"

	"novera/internal/paths"
)

// FileMutation describes a single reversible operation on a regular file.
// An empty revision requires absence. Moves always require a free destination.
type FileMutation struct {
	Path     string
	Revision string
	MoveTo   string
	Delete   bool
	Data     []byte
}

// EncodeFileText uses the editor's on-disk encoding for a reviewed text edit.
func EncodeFileText(content, encoding string) ([]byte, error) {
	return encodeText(content, encoding)
}

// EncodeFileTextPreserving retains an existing UTF-16 file's BOM choice. The
// caller must supply the original bytes from its revision-checked snapshot.
// A nil original selects the default representation for a new file.
func EncodeFileTextPreserving(content, encoding string, original []byte) ([]byte, error) {
	return encodeTextPreserving(content, encoding, original)
}

// ApplyFileMutation checks the reviewed generation and content while excluding
// workspace transitions and editor saves. External writers can still race the
// revision check, as with WriteFile. Moves and creates never replace an entry.
func ApplyFileMutation(s *Service, root string, generation uint64, change FileMutation) error {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	s.editorWriteMu.Lock()
	defer s.editorWriteMu.Unlock()
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return err
	}
	abs, err := paths.ResolveEntry(root, change.Path)
	if err != nil {
		return err
	}
	if len(change.Data) > approvalContentHashLimit {
		return ErrRawTooLarge
	}
	if change.Revision == "" {
		if change.Delete || change.MoveTo != "" {
			return os.ErrNotExist
		}
		if _, err := os.Lstat(abs); err == nil {
			return ErrStale
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	checkRevision := func() error {
		data, _, err := readRegularFileBounded(abs, approvalContentHashLimit)
		if err != nil {
			return err
		}
		if revisionOfBytes(data) != change.Revision {
			return ErrStale
		}
		return nil
	}
	switch {
	case change.MoveTo != "":
		if err := checkRevision(); err != nil {
			return err
		}
		return s.renameLocked(change.Path, change.MoveTo)
	case change.Delete:
		if err := checkRevision(); err != nil {
			return err
		}
		// Never recurse if a directory has replaced the reviewed file.
		return os.Remove(abs)
	default:
		return s.writeAtomic(abs, change.Data, func(tmp, dest string) error {
			// Check as late as possible, after staging and syncing the new data.
			if err := assertContainedReal(root, tmp); err != nil {
				return err
			}
			if change.Revision == "" {
				return renameNoReplace(tmp, dest)
			}
			if err := checkRevision(); err != nil {
				return err
			}
			return replaceExisting(tmp, dest)
		})
	}
}
