package workspace

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"novera/internal/paths"
)

// ListDir returns the immediate children of rel ("" or "." for the root),
// directories first then files, each sorted case-insensitively.
func (s *Service) ListDir(rel string) ([]Entry, error) {
	root, generation := s.workspaceSnapshot()
	abs, err := paths.Resolve(root, rel)
	if err != nil {
		return nil, err
	}
	dirents, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(dirents))
	for _, de := range dirents {
		childAbs := filepath.Join(abs, de.Name())
		childRel, err := paths.Rel(root, childAbs)
		if err != nil {
			continue
		}
		info, err := de.Info()
		var size, modMs int64
		if err == nil {
			size = info.Size()
			modMs = info.ModTime().UnixMilli()
		}
		entries = append(entries, Entry{
			Name:    de.Name(),
			Path:    childRel,
			IsDir:   de.IsDir(),
			Size:    size,
			ModTime: modMs,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir // dirs first
		}
		return lessFold(entries[i].Name, entries[j].Name)
	})
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return nil, err
	}
	return entries, nil
}

const maxAllFiles = 8000

// noiseDirs are skipped when walking the WHOLE tree — quick-open, workspace
// search, the Problems/diagnostics scan, and (transitively) the agent's file
// tools, which all delegate to those walks. The UI file tree (ListDir) is
// single-level and deliberately does NOT consult this set, so the explorer
// still shows everything.
//
// Entries are dependency, build-output, cache, tmp, and VCS-metadata
// directories across ecosystems. Collision-prone names that often hold real
// source (Debug, Release, packages, deps, env, …) are intentionally excluded:
// skipping a dir silently hides its files from search/diagnostics/the agent,
// so the set stays conservative.
var noiseDirs = map[string]bool{
	// VCS metadata
	".git": true, ".svn": true, ".hg": true, ".bzr": true,
	// JS/TS deps, caches, build output
	"node_modules": true, "bower_components": true, "jspm_packages": true,
	".yarn": true, ".pnpm-store": true, ".pnp": true, ".cache": true,
	".next": true, ".nuxt": true, ".svelte-kit": true, ".angular": true,
	".astro": true, ".docusaurus": true, ".gatsby": true, ".vite": true,
	".webpack": true, ".rollup.cache": true, ".parcel-cache": true, ".turbo": true,
	".fusebox": true, ".vercel": true, ".netlify": true, ".wrangler": true,
	".output": true, ".expo": true, ".serverless": true, ".firebase": true,
	".dynamodb": true, "_site": true, ".jekyll-cache": true, ".sass-cache": true,
	"elm-stuff": true,
	// generic build/output
	"dist": true, "build": true, "out": true, "bin": true, "obj": true,
	// Go / Rust / C / native
	"vendor": true, "target": true, ".cargo": true, ".build": true,
	"cmake-build-debug": true, "cmake-build-release": true, ".pio": true,
	".gocache": true, ".gotmp": true,
	// JVM / Scala
	".gradle": true, ".m2": true, ".sbt": true, ".ivy2": true,
	".bloop": true, ".metals": true, ".bsp": true, ".stack-work": true, ".dub": true,
	// Python
	"__pycache__": true, ".venv": true, "venv": true, ".tox": true, ".nox": true,
	".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true,
	".hypothesis": true, ".ipynb_checkpoints": true, ".eggs": true,
	// PHP / Ruby / Dart / Elixir
	".phpunit.cache": true, ".bundle": true, ".dart_tool": true, ".pub-cache": true,
	"_build": true, ".elixir_ls": true,
	// IDE / editor / tooling caches
	".idea": true, ".vs": true, ".history": true, ".scannerwork": true,
	// infra
	".terraform": true, ".terragrunt-cache": true, ".vagrant": true,
	// coverage / test artifacts
	"coverage": true, ".nyc_output": true, "TestResults": true,
	"BenchmarkDotNet.Artifacts": true,
	// iOS / macOS
	"Pods": true, "DerivedData": true, "Carthage": true,
	// temp
	"tmp": true, "temp": true, ".tmp": true,
}

// ListAllFiles returns slash-relative paths of every file under the workspace
// (skipping heavy/build directories), capped. Powers quick-open and search.
func (s *Service) ListAllFiles(ctx context.Context) ([]string, error) {
	out := make([]string, 0, 256)
	_, err := s.walkFiles(ctx, func(_, rel, _ string, _ fs.DirEntry) error {
		out = append(out, rel)
		if len(out) >= maxAllFiles {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func sizeOf(st os.FileInfo) int64 {
	if st == nil {
		return 0
	}
	return st.Size()
}

func modOf(st os.FileInfo) int64 {
	if st == nil {
		return 0
	}
	return st.ModTime().UnixMilli()
}

func lessFold(a, b string) bool {
	la, lb := len(a), len(b)
	for i := 0; i < la && i < lb; i++ {
		ca, cb := lowerASCII(a[i]), lowerASCII(b[i])
		if ca != cb {
			return ca < cb
		}
	}
	return la < lb
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}
