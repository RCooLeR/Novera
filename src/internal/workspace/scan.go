package workspace

import (
	"context"
	"io/fs"
	"path/filepath"
	"unicode/utf16"

	"novera/internal/paths"
)

// walkFiles is the common quick-open, search and diagnostics traversal. Skips
// count excluded entries, including one entry for each pruned subtree.
func (s *Service) walkFiles(ctx context.Context, visit func(root, rel, path string, entry fs.DirEntry) error) (int, error) {
	root, generation := s.workspaceSnapshot()
	if root == "" {
		return 0, nil
	}
	skipped := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
			return err
		}
		if walkErr != nil {
			if path == root {
				return walkErr
			}
			skipped++
			return nil
		}
		if entry.IsDir() {
			if path != root && noiseDirs[entry.Name()] {
				skipped++
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			skipped++
			return nil
		}
		rel, err := paths.Rel(root, path)
		if err != nil {
			skipped++
			return nil
		}
		return visit(root, rel, path, entry)
	})
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = s.validateWorkspaceSnapshot(root, generation)
	}
	return skipped, err
}

// Apply the Agent's path policy before accessing the contents of any file.
func (s *Service) scanText(ctx context.Context, allow func(string, string) bool, visit func(rel, text string) error) (int, error) {
	excluded := 0
	skipped, err := s.walkFiles(ctx, func(root, rel, path string, entry fs.DirEntry) error {
		if allow != nil && !allow(root, rel) {
			excluded++
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSearchFileBytes {
			excluded++
			return nil
		}
		data, _, err := readRegularFileBounded(path, maxSearchFileBytes)
		if err != nil || isBinary(data) {
			excluded++
			return nil
		}
		return visit(rel, string(data))
	})
	return skipped + excluded, err
}

// Monaco columns are one-based UTF-16 code unit positions.
func editorColumn(prefix string) int {
	column := 1
	for _, r := range prefix {
		column += utf16.RuneLen(r)
	}
	return column
}
