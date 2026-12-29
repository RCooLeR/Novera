// Package paths provides workspace-rooted path resolution with containment.
//
// Resolution checks the existing components at lookup time. A returned path
// does not pin those entries against concurrent filesystem changes.
package paths

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	securejoin "github.com/cyphar/filepath-securejoin"
)

// ErrNoWorkspace is returned when a path is resolved before a workspace is open.
var ErrNoWorkspace = errors.New("no workspace is open")

// ErrEscapesWorkspace is returned when a relative path would resolve outside
// the workspace root.
var ErrEscapesWorkspace = errors.New("path escapes the workspace")

// ErrRootNotAbsolute is returned when Resolve is given a root that is not an
// absolute, cleaned path. Containment is defined relative to root, so a
// relative/unclean root would silently change where "inside the workspace"
// points; we refuse it rather than guess.
var ErrRootNotAbsolute = errors.New("workspace root must be an absolute path")

// Resolve evaluates symlinks with root as the filesystem boundary. Whitespace
// is part of the filename, including at the ends of a UI path.
func Resolve(root, rel string) (string, error) {
	return resolve(root, rel, workspaceFS{})
}

// ResolveEntry returns the entry itself for create, rename and delete. Never
// follow a link in the parent path or reinterpret a final link as its target.
func ResolveEntry(root, rel string) (string, error) {
	rel = filepath.FromSlash(rel)
	parent, name := filepath.Split(rel)
	if !filepath.IsLocal(rel) || name == "" || name == "." || name == ".." || !validComponent(name) {
		return "", ErrEscapesWorkspace
	}
	dir, err := resolve(root, parent, workspaceFS{noLinks: true})
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

func resolve(root, rel string, vfs workspaceFS) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", ErrNoWorkspace
	}
	// Self-enforce the precondition every caller's containment depends on:
	// root must be absolute and cleaned. (Today workspace.Open passes an
	// EvalSymlinks'd Abs root; this guards future callers.)
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) {
		return "", ErrRootNotAbsolute
	}
	// SecureJoin clamps absolute and escaping paths to the root. Refuse
	// those inputs instead of silently selecting a different workspace file.
	if rel != "" && !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", ErrEscapesWorkspace
	}
	if vfs.noLinks {
		info, err := os.Lstat(root)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", ErrEscapesWorkspace
		}
	}
	return securejoin.SecureJoinVFS(root, rel, vfs)
}

type workspaceFS struct {
	noLinks bool
}

// Win32 can silently strip trailing spaces or periods and address a sibling.
func validComponent(name string) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	return filepath.IsLocal(name) && !windowsDeviceName(name) && !strings.ContainsAny(name, `<>:"|?*`) &&
		strings.IndexFunc(name, func(r rune) bool { return r < 32 }) < 0 &&
		!strings.HasSuffix(name, " ") && !strings.HasSuffix(name, ".")
}

// Reserve device stems even if the host currently supports opening a
// literal file with that spelling. Extension handling varies by Win32 API.
func windowsDeviceName(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		switch stem[3:] {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
			return true
		}
	}
	return false
}

func (vfs workspaceFS) Lstat(name string) (os.FileInfo, error) {
	if !validComponent(filepath.Base(name)) {
		return nil, ErrEscapesWorkspace
	}
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	// Since Go 1.23 a Windows junction is irregular, not a symlink.
	// Check every component, including those reached via a symbolic link.
	if info.Mode()&os.ModeIrregular != 0 && !info.IsDir() ||
		vfs.noLinks && info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrEscapesWorkspace
	}
	return info, nil
}

func (workspaceFS) Readlink(name string) (string, error) {
	return os.Readlink(name)
}

// Rel returns the slash-separated path of abs relative to root, or an error if
// abs is not contained within root. On Windows the containment test is
// case-insensitive (the filesystem is), since abs can arrive from external
// sources — e.g. filesystem-watch events — whose drive-letter / component
// casing differs from the stored root; the returned path preserves abs's real
// casing by slicing it rather than lower-casing.
func Rel(root, abs string) (string, error) {
	rel, err := filepath.Rel(root, abs)
	if err == nil && !escapesRoot(rel) {
		return filepath.ToSlash(rel), nil
	}
	if runtime.GOOS == "windows" {
		cleanRoot := filepath.Clean(root)
		cleanAbs := filepath.Clean(abs)
		lr := strings.ToLower(cleanRoot)
		la := strings.ToLower(cleanAbs)
		if la == lr {
			return ".", nil
		}
		if prefix := lr + string(filepath.Separator); strings.HasPrefix(la, prefix) {
			return filepath.ToSlash(cleanAbs[len(prefix):]), nil
		}
	}
	if err != nil {
		return "", err
	}
	return "", ErrEscapesWorkspace
}

func escapesRoot(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
