package document

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"novera/internal/persistfile"
)

const (
	maxSavedIndexes    = 256
	maxSavedIndexBytes = 256 << 20
)

// Caller holds indexCachePublication. Admit only writes that fit the budget.
// Version 2 stores no source path, so a missing source cannot safely identify
// an obsolete entry. Leave removal to the explicit Clear saved indexes action.
func fitsIndexBudget(path string, size int64, slots int, remaining int64) (bool, error) {
	dir, err := openIndexCacheRoot()
	if err != nil {
		return false, err
	}
	if dir == nil {
		return slots > 0 && size <= remaining, nil
	}
	defer dir.Close()
	if filepath.Dir(path) != dir.Name() {
		return false, persistfile.ErrUnsafePath
	}
	listing, err := dir.Open(".")
	if err != nil {
		return false, err
	}
	defer listing.Close()
	for {
		entries, readErr := listing.ReadDir(128)
		for _, entry := range entries {
			name := entry.Name()
			if name == filepath.Base(path) {
				managed, err := isManagedIndex(dir, name)
				if err != nil || !managed {
					return false, err
				}
				continue
			}
			stem, ok := strings.CutSuffix(name, indexCacheSuffix)
			if !ok || !isIndexDigest(stem) || !entry.Type().IsRegular() {
				continue
			}
			info, err := dir.Lstat(name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return false, err
			}
			slots--
			remaining -= info.Size()
			if slots <= 0 || size > remaining {
				return false, nil
			}
		}
		if errors.Is(readErr, io.EOF) {
			return slots > 0 && size <= remaining, nil
		}
		if readErr != nil {
			return false, readErr
		}
	}
}
