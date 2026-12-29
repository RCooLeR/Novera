package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"novera/internal/paths"
)

// ErrTransformOutputAliasesInput is returned when a data transform's output
// resolves to the same file as its input. Legacy transforms do not implement
// in-place semantics, so accepting this would replace or truncate the source.
var ErrTransformOutputAliasesInput = errors.New("transform output aliases its input")

// Pin input, output and artifact registration to one workspace instance.
// Streaming doesn't block a workspace switch. Publication does a final
// check under the same transition lock as Open and Close.
type transformWorkspace struct {
	service    *Service
	root       string
	generation uint64
}

func (s *Service) beginTransform() transformWorkspace {
	root, generation := s.workspaceSnapshot()
	return transformWorkspace{service: s, root: root, generation: generation}
}

func (w transformWorkspace) validate() error {
	return w.service.validateWorkspaceSnapshot(w.root, w.generation)
}

// transformOutput stages a transform in the destination directory and only
// publishes it after the producer, file sync, and close have all succeeded.
type transformOutput struct {
	workspace transformWorkspace
	finalPath string
	tempPath  string
	file      *os.File
	published bool
}

// newTransformOutput validates source/destination separation and creates an
// exclusive, same-directory temporary output. source must be the exact handle
// the transform will read so identity checks are tied to the opened input, not
// just to a pathname that can race.
func (w transformWorkspace) newTransformOutput(sourcePath string, source *os.File, outRel string) (*transformOutput, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	if source == nil {
		return nil, errors.New("transform input is not open")
	}
	sourceInfo, err := source.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect transform input: %w", err)
	}
	outAbs, err := prepOutput(w.root, outRel)
	if err != nil {
		return nil, err
	}
	if equalTransformPath(sourcePath, outAbs) {
		return nil, transformAliasError(sourcePath, outAbs)
	}

	// Even dangling links occupy the destination. Resolve a symbolic link
	// only to provide the more specific input-alias diagnostic.
	if info, statErr := os.Lstat(outAbs); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if target, err := paths.Resolve(w.root, outRel); err == nil && equalTransformPath(sourcePath, target) {
				return nil, transformAliasError(sourcePath, outAbs)
			}
		} else if info.Mode().IsRegular() && os.SameFile(sourceInfo, info) {
			return nil, transformAliasError(sourcePath, outAbs)
		}
		return nil, fmt.Errorf("transform output %q already exists: %w", outRel, fs.ErrExist)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect transform output: %w", statErr)
	}

	tmp, err := os.CreateTemp(filepath.Dir(outAbs), ".novera-transform-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("create staged transform output: %w", err)
	}
	return &transformOutput{
		workspace: w,
		finalPath: outAbs,
		tempPath:  tmp.Name(),
		file:      tmp,
	}, nil
}

func (o *transformOutput) Write(p []byte) (int, error) {
	if o == nil || o.file == nil {
		return 0, errors.New("transform output is closed")
	}
	return o.file.Write(p)
}

// commit publishes exclusively. The early existence check is for diagnostics
// only: another writer can claim the name at any time during the transform.
func (o *transformOutput) commit() error {
	if o == nil || o.file == nil {
		return errors.New("transform output is closed")
	}
	if err := o.file.Sync(); err != nil {
		return fmt.Errorf("sync staged transform output: %w", err)
	}
	if err := o.file.Close(); err != nil {
		o.file = nil
		return fmt.Errorf("close staged transform output: %w", err)
	}
	o.file = nil

	s := o.workspace.service
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	if err := o.workspace.validate(); err != nil {
		return err
	}
	if err := assertContainedReal(o.workspace.root, o.tempPath); err != nil {
		return err
	}
	if err := renameNoReplace(o.tempPath, o.finalPath); err != nil {
		return fmt.Errorf("publish transform output: %w", err)
	}
	o.published = true
	if err := syncTransformDirectory(o.finalPath); err != nil {
		return fmt.Errorf("sync transform output directory: %w", err)
	}
	return nil
}

// abort closes and removes an unpublished staged file. It is safe to defer
// immediately after newTransformOutput succeeds.
func (o *transformOutput) abort() {
	if o == nil {
		return
	}
	if o.file != nil {
		_ = o.file.Close()
		o.file = nil
	}
	if !o.published && o.tempPath != "" && assertContainedReal(o.workspace.root, o.tempPath) == nil {
		_ = os.Remove(o.tempPath)
	}
}

func equalTransformPath(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func transformAliasError(sourcePath, outputPath string) error {
	return fmt.Errorf("%w: input %q and output %q identify the same file", ErrTransformOutputAliasesInput, sourcePath, outputPath)
}

func syncTransformDirectory(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil && runtime.GOOS != "windows" {
		return err
	}
	return nil
}
