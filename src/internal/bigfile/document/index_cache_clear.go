package document

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"novera/internal/bigfile/settings"
	"novera/internal/persistfile"
)

// ClearIndexCache removes only recognized central Novera line indexes.
// It never traverses subdirectories, removes a directory, touches a legacy
// cache or follows a link. A partial failure includes the successful count.
func ClearIndexCache() (int, error) {
	indexCachePublication.Lock()
	defer indexCachePublication.Unlock()
	indexCacheEpoch.Add(1)
	dir, err := openIndexCacheRoot()
	if err != nil || dir == nil {
		return 0, err
	}
	defer dir.Close()
	listing, err := dir.Open(".")
	if err != nil {
		return 0, err
	}
	defer listing.Close()
	removed := 0
	for {
		entries, readErr := listing.ReadDir(128)
		for _, entry := range entries {
			name := entry.Name()
			stem, ok := strings.CutSuffix(name, indexCacheSuffix)
			if !ok || !isIndexDigest(stem) || !entry.Type().IsRegular() {
				continue
			}
			valid, err := isManagedIndex(dir, name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return removed, err
			}
			if !valid {
				continue
			}
			if err := dir.Remove(name); err != nil {
				return removed, err
			}
			removed++
		}
		if errors.Is(readErr, io.EOF) {
			return removed, nil
		}
		if readErr != nil {
			return removed, readErr
		}
	}
}

func isIndexDigest(s string) bool {
	if len(s) != 2*sha256.Size || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func isManagedIndex(dir *os.Root, name string) (bool, error) {
	info, err := dir.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return false, err
	}
	file, err := dir.Open(name)
	if err != nil {
		return false, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return false, err
	}
	// Parse only the bounded header before the (potentially large) anchors.
	// An unrelated file with a matching suffix must survive a clear.
	dec := json.NewDecoder(io.LimitReader(file, 64<<10))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return false, nil
	}
	var version int
	var digest string
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false, nil
		}
		switch key {
		case "version":
			err = dec.Decode(&version)
		case "sampleHash":
			err = dec.Decode(&digest)
		case "index":
			return (version == legacyIndexCacheVersion || version == indexCacheVersion) && isIndexDigest(digest), nil
		default:
			var ignored json.RawMessage
			err = dec.Decode(&ignored)
		}
		if err != nil {
			return false, nil
		}
	}
	return false, nil
}

// openIndexCacheRoot returns a nil root when the cache has not been created.
func openIndexCacheRoot() (*os.Root, error) {
	root, err := settings.ConfigDir()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(root) {
		return nil, persistfile.ErrUnsafePath
	}
	for _, part := range []string{"", "cache", "indexes"} {
		root = filepath.Join(root, part)
		info, err := os.Lstat(root)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, persistfile.ErrUnsafePath
		}
	}
	return os.OpenRoot(root)
}
