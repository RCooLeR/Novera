package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"unicode/utf8"

	"novera/internal/paths"
)

// ReadFile returns file content for the editor. Binary or oversized files are
// flagged and returned with empty content so the UI can render a placeholder.
func (s *Service) ReadFile(rel string) (FileContent, error) {
	return s.readFile(rel, "")
}

func (s *Service) readFile(rel, selected string) (FileContent, error) {
	root, generation := s.workspaceSnapshot()
	abs, err := paths.Resolve(root, rel)
	if err != nil {
		return FileContent{}, err
	}
	data, st, err := readRegularFileBounded(abs, maxEditorBytes)
	out := FileContent{Path: rel}
	if st != nil {
		out.Size = st.Size()
	}
	if errors.Is(err, ErrRawTooLarge) {
		out.TooLarge = true
		// Derive the revision from the file's metadata rather than reading the
		// whole (potentially huge) file just to hash it — oversized files are
		// never editable through the editor, so a cheap stat token suffices.
		out.Revision = revisionOfStat(st)
		if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
			return FileContent{}, err
		}
		return out, nil
	}
	if err != nil {
		return FileContent{}, err
	}
	out.Revision = revisionOfBytes(data)
	// Decode known text encodings (UTF-8/BOM, UTF-16 LE/BE, Latin-1) so non-UTF-8
	// text opens readable instead of as a hex dump; only genuinely binary data is
	// flagged. Content is normalised to UTF-8; Encoding records the original.
	text, enc, ok := decodeText(data)
	if !ok {
		out.Binary = true
		if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
			return FileContent{}, err
		}
		return out, nil
	}
	if selected != "" {
		if enc != encLatin1 {
			return FileContent{}, errors.New("file no longer has an unknown encoding. Reload it first")
		}
		text, err = decodeLegacyText(data, selected)
		if err != nil {
			return FileContent{}, err
		}
		enc = selected
	}
	out.Content = text
	out.Encoding = enc
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return FileContent{}, err
	}
	return out, nil
}

// WriteFile writes content atomically. If the file already exists and
// expectedRevision is non-empty, the on-disk revision must match or ErrStale is
// returned (optimistic concurrency). Content is UTF-8. The encoding from
// ReadFile or ReadFileWithEncoding selects the on-disk representation.
func (s *Service) WriteFile(rel, content, expectedRevision, encoding string) (WriteResult, error) {
	root, generation := s.workspaceSnapshot()
	return s.writeFileInWorkspace(root, generation, rel, content, expectedRevision, encoding)
}

func (s *Service) writeFileInWorkspace(root string, generation uint64, rel, content, expectedRevision, encoding string) (WriteResult, error) {
	if expectedRevision == "" {
		s.transitionMu.Lock()
		defer s.transitionMu.Unlock()
	}
	s.editorWriteMu.Lock()
	defer s.editorWriteMu.Unlock()

	currentRoot, currentGeneration := s.workspaceSnapshot()
	if currentGeneration != generation || currentRoot != root {
		return WriteResult{}, ErrWorkspaceChanged
	}
	resolve := paths.Resolve
	if expectedRevision == "" {
		resolve = paths.ResolveEntry
	}
	abs, err := resolve(root, rel)
	if err != nil {
		return WriteResult{}, err
	}
	var original []byte
	if expectedRevision == "" {
		if _, statErr := os.Lstat(abs); statErr == nil {
			return WriteResult{}, ErrStale
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return WriteResult{}, statErr
		}
	} else if err := assertContainedReal(root, abs); err != nil {
		return WriteResult{}, err
	} else if _, statErr := os.Stat(abs); statErr == nil {
		// File exists: optimistic-concurrency check. editorWriteMu makes the
		// check-and-rename sequence exclusive among this service's callers.
		// An empty revision means the caller observed an absent path and is
		// attempting a create. It is never permission to overwrite a file that
		// appeared in the meantime; explicit conflict resolution must first read
		// that file and submit its exact current revision.
		original, _, err = readRegularFileBounded(abs, maxEditorBytes)
		if err != nil {
			return WriteResult{}, err
		}
		current := revisionOfBytes(original)
		if current != expectedRevision {
			return WriteResult{}, ErrStale
		}
	} else {
		// The editor expected a specific existing version but the file is gone
		// (deleted/moved out from under it). Deletion is a change too — treat it
		// as stale rather than silently resurrecting the file. An unconditional
		// create (expectedRevision == "") is still allowed to fall through.
		if os.IsNotExist(statErr) {
			return WriteResult{}, ErrStale
		}
		return WriteResult{}, statErr
	}
	data, err := encodeTextPreserving(content, encoding, original)
	if err != nil {
		return WriteResult{}, err
	}
	publish := func(tmp, dest string) error {
		if err := assertContainedReal(root, tmp); err != nil {
			return err
		}
		if revisionOfFile(dest) != expectedRevision {
			return ErrStale
		}
		return replaceExisting(tmp, dest)
	}
	if expectedRevision == "" {
		publish = func(tmp, dest string) error {
			if err := assertContainedReal(root, tmp); err != nil {
				return err
			}
			if err := renameNoReplace(tmp, dest); errors.Is(err, os.ErrExist) {
				return ErrStale
			} else {
				return err
			}
		}
	}
	var warning string
	if err := s.writeAtomic(abs, data, publish, func(message string) { warning = message }); err != nil {
		return WriteResult{}, err
	}
	return WriteResult{Path: rel, Revision: revisionOfBytes(data), Warning: warning}, nil
}

// ReadRawBounded returns exact bytes only when the target is a regular file no
// larger than maxBytes. It stats before allocating and still reads through a
// max+1 limiter so concurrent growth cannot bypass the cap.
func ReadRawBounded(s *Service, rel string, maxBytes int64) (data []byte, existed bool, err error) {
	abs, err := paths.Resolve(s.Root(), rel)
	if err != nil {
		return nil, false, err
	}
	b, _, err := readRegularFileBounded(abs, maxBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, true, err
	}
	return b, true, nil
}

// readRegularFileBounded validates the path and the exact opened file before
// allocating, then enforces the same byte ceiling while reading. The opened
// identity comparison closes the ordinary lstat-to-open symlink substitution
// race; the max+1 read closes the size-check-to-read growth race.
func readRegularFileBounded(path string, maxBytes int64) ([]byte, os.FileInfo, error) {
	if maxBytes < 0 {
		return nil, nil, errors.New("raw read limit must be non-negative")
	}
	if maxBytes == math.MaxInt64 {
		return nil, nil, errors.New("raw read limit is too large to detect overflow safely")
	}
	pathInfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if pathInfo.Mode()&os.ModeSymlink != 0 || !pathInfo.Mode().IsRegular() {
		return nil, pathInfo, fmt.Errorf("%w: %s", ErrRawNotRegular, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	openedInfo, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !openedInfo.Mode().IsRegular() || !os.SameFile(pathInfo, openedInfo) {
		return nil, openedInfo, fmt.Errorf("%w: %s changed while opening", ErrRawNotRegular, path)
	}
	if openedInfo.Size() > maxBytes {
		return nil, openedInfo, fmt.Errorf("%w: %s is %d bytes (limit %d)", ErrRawTooLarge, path, openedInfo.Size(), maxBytes)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, openedInfo, err
	}
	if currentInfo, statErr := f.Stat(); statErr == nil {
		openedInfo = currentInfo
	}
	if int64(len(b)) > maxBytes {
		return nil, openedInfo, fmt.Errorf("%w: %s grew while being read (limit %d)", ErrRawTooLarge, path, maxBytes)
	}
	return b, openedInfo, nil
}

// WriteRaw writes exact bytes atomically (path-contained, watcher-suppressed),
// without the editor's encoding/optimistic-revision handling. It is package
// scoped from the bridge's perspective and callable only by trusted Go code.
func WriteRaw(s *Service, rel string, data []byte) error {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	s.editorWriteMu.Lock()
	defer s.editorWriteMu.Unlock()
	root := s.Root()
	abs, err := paths.Resolve(root, rel)
	if err != nil {
		return err
	}
	if err := assertContainedReal(root, abs); err != nil {
		return err
	}
	publish := replaceExisting
	if _, err := os.Lstat(abs); errors.Is(err, os.ErrNotExist) {
		publish = renameNoReplace
	} else if err != nil {
		return err
	}
	return s.writeAtomic(abs, data, publish)
}

// --- helpers ---

// assertContainedReal re-checks, immediately before a mutating filesystem
// operation, that abs still resolves (after evaluating symlinks on its existing
// prefix) to a location inside root. paths.Resolve already guarantees lexical
// containment; this narrows the TOCTOU window in which a path component could be
// swapped for an out-of-root symlink between Resolve and the operation. It is
// best-effort defense in depth, not a substitute for openat-style fd pinning,
// and the optimistic-revision checks remain advisory.
func assertContainedReal(root, abs string) error {
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return paths.ErrEscapesWorkspace
	}
	rel, err := paths.Rel(root, abs)
	if err != nil {
		return err
	}
	// Resolve checks each existing ancestor even for deeply nested new files.
	// A different result means a previously resolved component became a link.
	resolved, err := paths.Resolve(root, rel)
	if err != nil {
		return err
	}
	if resolved != abs {
		return paths.ErrEscapesWorkspace
	}
	return nil
}

func (s *Service) writeAtomic(abs string, data []byte, publish func(string, string) error, warnings ...func(string)) (err error) {
	if s.selfWrite != nil {
		s.selfWrite.Suppress(abs)
		if tracker, ok := s.selfWrite.(interface{ FinishWrite(string, string) }); ok {
			defer func() {
				var revision string
				if err == nil {
					revision = revisionOfBytes(data)
				}
				tracker.FinishWrite(abs, revision)
			}()
		}
	}
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".novera-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op if rename succeeded
	if err := prepareReplacement(tmp, abs); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	err = publish(tmpName, abs)
	var warning *savedWithBackupWarning
	if errors.As(err, &warning) {
		if len(warnings) > 0 && warnings[0] != nil {
			warnings[0](warning.Error())
		}
		return nil
	}
	return err
}

// A committed replacement is successful even when deleting its private backup
// fails. Keep that warning separate from an unsuccessful save, including for
// watcher acknowledgement and callers that do not expose a warning field.
type savedWithBackupWarning struct{ path string }

func (e *savedWithBackupWarning) Error() string {
	return fmt.Sprintf("File saved. The original backup could not be removed and remains at %q", e.path)
}

func revisionOfBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func revisionOfFile(abs string) string {
	data, info, err := readRegularFileBounded(abs, maxEditorBytes)
	if errors.Is(err, ErrRawTooLarge) {
		return revisionOfStat(info)
	}
	if err != nil {
		return ""
	}
	return revisionOfBytes(data)
}

// revisionOfStat is a cheap content-revision token for files we deliberately do
// not read in full (oversized). It is opaque and only compared for equality.
func revisionOfStat(st os.FileInfo) string {
	if st == nil {
		return ""
	}
	return fmt.Sprintf("stat:%d:%d", st.Size(), st.ModTime().UnixNano())
}

func isBinary(data []byte) bool {
	n := len(data)
	if n > binarySniffBytes {
		n = binarySniffBytes
	}
	head := data[:n]
	if bytes.IndexByte(head, 0) >= 0 {
		return true
	}
	// Invalid UTF-8 signals binary — but only treat it as such for a genuinely
	// malformed head, not when we merely sliced through the final rune at the
	// sniff boundary. When the window was truncated (n < len(data)), trim up to
	// 3 trailing bytes (a UTF-8 rune is at most 4 bytes) and re-check; if a prefix
	// becomes valid, it was just a clipped final rune, so treat as text.
	if n > 0 && !utf8.Valid(head) {
		if n < len(data) {
			for k := 0; k < 3 && len(head) > 1; k++ {
				head = head[:len(head)-1]
				if utf8.Valid(head) {
					return false
				}
			}
		}
		return true
	}
	return false
}
