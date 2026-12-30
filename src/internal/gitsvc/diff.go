package gitsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"novera/internal/paths"
	"novera/internal/workspace"
)

// Diff returns the two sides of a change for the Monaco diff editor. When
// staged is true it shows HEAD vs the index (what `git diff --cached` shows);
// otherwise it shows the index vs the working tree (what `git diff` shows), so
// the staged and unstaged rows of one file render their distinct diffs instead
// of an identical HEAD-vs-worktree view.
func (s *Service) Diff(rel, oldRel string, staged bool) (DiffContent, error) {
	root := s.root()
	out := DiffContent{Path: rel}
	if root.err != nil {
		return out, root.err
	}
	if err := s.requireRepositoryRoot(root); err != nil {
		return out, err
	}
	clean, err := cleanRelPath(rel)
	if err != nil {
		out.Message = err.Error()
		return out, nil
	}
	// For renames, the HEAD side lives at the old path.
	headPath := clean
	if oldRel != "" {
		if oldClean, oldErr := cleanRelPath(oldRel); oldErr == nil {
			headPath = oldClean
		}
	}

	// Defense in depth beyond cleanRelPath's blacklist: confirm both the
	// working-tree path and the (possibly renamed) HEAD path resolve INSIDE the
	// workspace via securejoin before either side is read.
	if _, rerr := paths.Resolve(root.path, clean); rerr != nil {
		out.Message = rerr.Error()
		return out, nil
	}
	if _, rerr := paths.Resolve(root.path, headPath); rerr != nil {
		out.Message = rerr.Error()
		return out, nil
	}

	var oldText, newText string
	indexText, indexErr := s.readIndexFile(root, clean)
	switch {
	case errors.Is(indexErr, errUnmergedIndex):
		out.Message = "Git has unmerged versions of this file. Resolve the conflict in the editor or Terminal."
		return out, nil
	case errors.Is(indexErr, errGitOutputTooLarge):
		out.Message = "File too large to diff."
		return out, nil
	case errors.Is(indexErr, context.DeadlineExceeded):
		out.Message = "Couldn't load the index version — Git timed out. Try again."
		return out, nil
	case indexErr != nil:
		return out, fmt.Errorf("load index file: %w", indexErr)
	}
	if staged {
		oldText, _, err = s.gitShow(root, "HEAD:./"+headPath)
		newText = indexText
		if errors.Is(err, errGitOutputTooLarge) {
			out.Message = "File too large to diff."
			return out, nil
		}
		if errors.Is(err, context.DeadlineExceeded) {
			out.Message = "Couldn't load the diff — git timed out. Try again."
			return out, nil
		}
		if err != nil {
			return out, fmt.Errorf("load committed file: %w", err)
		}
	} else {
		oldText = indexText
		// Resolve the working-tree path through securejoin so a symlinked entry
		// can't make us read a file outside the workspace.
		abs, rerr := paths.Resolve(root.path, clean)
		if rerr != nil {
			return out, rerr
		}
		data, tooLarge, readErr := readFileLimited(abs, maxDiffBytes)
		if tooLarge {
			out.Message = "File too large to diff."
			return out, nil
		}
		if readErr == nil { // empty if deleted
			newText = string(data)
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return out, readErr
		}
	}

	if isBinary([]byte(oldText)) || isBinary([]byte(newText)) {
		out.Binary = true
		out.Message = "Binary file — diff not shown."
		return out, nil
	}
	// The JSON bridge would replace distinct invalid bytes with the same
	// replacement character and could show changed lines as identical.
	if !utf8.ValidString(oldText) || !utf8.ValidString(newText) {
		out.Message = nonUTF8Diff
		return out, nil
	}
	if len(oldText) > maxDiffBytes || len(newText) > maxDiffBytes {
		return DiffContent{Path: rel, Message: "File too large to diff."}, nil
	}
	out.OldText = oldText
	out.NewText = newText
	return out, nil
}

const nonUTF8Diff = "This diff contains non-UTF-8 text. Review the original bytes in Terminal."

var errUnmergedIndex = errors.New("unmerged Git index")

func (s *Service) readIndexFile(root gitWorkspace, path string) (string, error) {
	entries, err := s.gitAt(root, diffTimeout, "ls-files", "--stage", "-z", "--", path)
	if err != nil {
		return "", err
	}
	for entry := range strings.SplitSeq(entries, "\x00") {
		metadata, name, ok := strings.Cut(entry, "\t")
		if !ok || name != path {
			continue
		}
		fields := strings.Fields(metadata)
		if len(fields) != 3 || !isObjectID(fields[1]) {
			return "", errors.New("invalid Git index entry")
		}
		if fields[2] != "0" {
			return "", errUnmergedIndex
		}
		if fields[0] == "160000" {
			return "Submodule commit " + fields[1] + "\n", nil
		}
		content, truncated, err := s.gitOutputAt(root, diffTimeout, maxDiffBytes, "cat-file", "blob", fields[1])
		if truncated && err == nil {
			return "", errGitOutputTooLarge
		}
		return content, err
	}
	return "", nil
}

// gitShow returns the content of a path at a git ref-spec (e.g. "HEAD:./x" for
// the committed version, ":./x" for the staged/index version), whether it exists
// there, and the underlying error (so a timeout can be told apart from a path
// that simply isn't present at that ref).
func (s *Service) gitShow(root gitWorkspace, spec string) (string, bool, error) {
	out, truncated, err := s.gitOutputAt(root, diffTimeout, maxDiffBytes, "show", spec)
	if err != nil {
		if isMissingGitObjectError(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if truncated {
		return "", false, errGitOutputTooLarge
	}
	return out, true, nil
}

// UnifiedDiff returns a unified `git diff HEAD` for rel (or the whole worktree
// when rel is empty), capped. Used by the agent's git_diff tool and available
// to the UI.
func (s *Service) UnifiedDiff(rel string) (string, error) {
	root := s.root()
	if root.err != nil {
		return "", root.err
	}
	if err := s.requireRepositoryRoot(root); err != nil {
		return "", err
	}
	if rel != "" {
		clean, err := cleanRelPath(rel)
		if err != nil {
			return "", err
		}
		return s.unifiedDiff(root, clean, false)
	}
	return s.unifiedDiff(root, "", false)
}

// FileDiff restricts Agent reads to one literal file. A Git pathspec can
// also match a historical directory, so verify the returned patch as well.
func FileDiff(s *Service, rel string) (string, error) {
	root := s.root()
	if root.err != nil {
		return "", root.err
	}
	path := filepath.FromSlash(rel)
	if filepath.Clean(path) != path || strings.ContainsAny(rel, ":\r\n\x00") {
		return "", errors.New("a literal workspace file path is required")
	}
	abs, err := paths.ResolveEntry(root.path, path)
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(abs); err == nil {
		if !info.Mode().IsRegular() {
			return "", workspace.ErrRawNotRegular
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return s.unifiedDiff(root, filepath.ToSlash(path), true)
}

func (s *Service) unifiedDiff(root gitWorkspace, rel string, singleFile bool) (string, error) {
	args := []string{"diff"}
	if singleFile {
		args = append(args, "--no-renames", "--relative", "--no-color", "--src-prefix=a/", "--dst-prefix=b/")
	}
	if _, headErr := s.gitAt(root, statusTimeout, "rev-parse", "--verify", "--quiet", "HEAD"); headErr == nil {
		args = append(args, "HEAD")
	} else if isUnbornHeadError(headErr) {
		// An unborn repository has no HEAD. Git's cached diff compares the index
		// to the empty tree and remains useful instead of failing with exit 128.
		args = append(args, "--cached")
	} else {
		return "", headErr
	}
	if rel != "" {
		args = append(args, "--", rel)
	}
	// Read a few bytes beyond the display cap so an invalid legacy byte at
	// that boundary cannot be mistaken for a cut UTF-8 sequence and hidden.
	out, truncated, err := s.gitOutputAt(root, diffTimeout, maxDiffBytes+utf8.UTFMax-1, args...)
	if err != nil {
		return "", err
	}
	if singleFile && out != "" {
		header := "diff --git a/" + rel + " b/" + rel + "\n"
		if !strings.HasPrefix(out, header) || strings.Contains(out, "\ndiff --") {
			return "", errors.New("Git returned a patch outside the requested file")
		}
	}
	return boundedUTF8Diff(out, maxDiffBytes, truncated)
}

func boundedUTF8Diff(value string, limit int, truncated bool) (string, error) {
	for offset := 0; offset < len(value); {
		rest := value[offset:]
		if !utf8.FullRuneInString(rest) {
			// Only an acquisition cap can split a rune. The lookahead ensures
			// this uncertain tail is outside every byte we will display.
			if !truncated || offset < limit {
				return "", errors.New(nonUTF8Diff)
			}
			value = value[:offset]
			break
		}
		r, size := utf8.DecodeRuneInString(rest)
		if r == utf8.RuneError && size == 1 {
			return "", errors.New(nonUTF8Diff)
		}
		offset += size
	}
	if len(value) > limit {
		end := limit
		for end > 0 && !utf8.RuneStart(value[end]) {
			end--
		}
		value = value[:end]
		truncated = true
	}
	if truncated {
		value += "\n…(diff truncated)"
	}
	return value, nil
}

func readFileLimited(path string, limit int) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, false, err
	}
	if info.Size() > int64(limit) {
		f.Close()
		return nil, true, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	closeErr := f.Close()
	if err != nil {
		return nil, false, err
	}
	if closeErr != nil {
		return nil, false, closeErr
	}
	if len(data) > limit {
		return nil, true, nil
	}
	return data, false, nil
}

func isUnbornHeadError(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 1
}

func isMissingGitObjectError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "exists on disk, but not in") ||
		strings.Contains(text, "does not exist in") ||
		strings.Contains(text, "path not in the working tree") ||
		strings.Contains(text, "invalid object name 'head'") ||
		strings.Contains(text, "not a valid object name head")
}

func trimTruncatedUTF8(value string) string {
	if utf8.ValidString(value) {
		return value
	}
	// A cap can split only the final rune. Try removing at most one UTF-8
	// sequence before falling back to replacement for pre-existing invalid data.
	for remove := 1; remove <= utf8.UTFMax && remove <= len(value); remove++ {
		candidate := value[:len(value)-remove]
		if utf8.ValidString(candidate) {
			return candidate
		}
	}
	return strings.ToValidUTF8(value, "�")
}

func isBinary(data []byte) bool {
	n := len(data)
	if n > 8000 {
		n = 8000
	}
	return bytes.IndexByte(data[:n], 0) >= 0
}
