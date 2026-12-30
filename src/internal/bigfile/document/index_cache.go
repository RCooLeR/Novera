package document

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"novera/internal/bigfile/cachepath"
	"novera/internal/bigfile/fileio"
	"novera/internal/bigfile/lineindex"
	"novera/internal/persistfile"
)

const legacyIndexCacheVersion = 1
const indexCacheVersion = 2
const indexCacheSuffix = ".novera-index.json"
const maxIndexCacheFileSize = 32 * 1024 * 1024
const indexCacheFingerprintChunkSize = 1024 * 1024

type indexCacheFile struct {
	Version         int                `json:"version"`
	Path            string             `json:"path,omitempty"` // read-only v1 compatibility
	Size            int64              `json:"size"`
	ModTimeUnixNano int64              `json:"modTimeUnixNano"`
	SampleHash      string             `json:"sampleHash"`
	Index           lineindex.Snapshot `json:"index"`
}

func indexCachePath(path string) string {
	central, err := cachepath.SourcePath("indexes", path, indexCacheSuffix)
	if err == nil {
		return central
	}
	// A missing user cache directory must never authorize creating or
	// replacing a sidecar beside the user's source file.
	return ""
}

func (d *FileDocument) buildIndex(ctx context.Context) error {
	epoch := indexCacheEpoch.Load()
	f, err := d.openIndexSource(ctx)
	if err != nil {
		return err
	}
	defer f.Close()
	source := io.NewSectionReader(f, 0, d.size)
	// Files above the hydration limit always build their index live. A
	// digest and cache write would only consume CPU and managed storage.
	if !shouldLoadIndexCacheSynchronously(d.size) || d.meta.EncodingOverride != "" ||
		!persistentIndexCacheEnabled() || indexCachePath(d.path) == "" {
		if err := d.idx.BuildWithEncoding(ctx, source, d.meta.Encoding); err != nil {
			return err
		}
		return d.ValidateUnchanged()
	}
	// Fingerprint the exact bytes fed to the scanner under its cancellation
	// budget. Closing a document no longer waits on a second full-file pass.
	hash := sha256.New()
	if err := d.idx.BuildWithEncoding(ctx, io.TeeReader(source, hash), d.meta.Encoding); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.ValidateUnchanged(); err != nil {
		return err
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	d.indexSampleHashMu.Lock()
	d.indexSampleHash = digest
	d.indexSampleHashMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// The in-memory index remains usable if the optional cache cannot be saved.
	_ = publishIndexCache(indexCachePath(d.path), d.path, d.size, d.mtime, digest, d.idx.Snapshot(), true, epoch)
	return ctx.Err()
}

// legacyIndexCachePath is retained as read-only compatibility with recovery
// sidecars written beside source files by the pre-Novera large-file engine.
func legacyIndexCachePath(path string) string {
	return path + ".quarry-index.json"
}

func legacyCentralIndexCachePath(path string) (string, bool) {
	legacy, available, err := cachepath.LegacySourcePath("indexes", path, ".quarry-index.json")
	if err != nil || !available {
		return "", false
	}
	return legacy, true
}

func computeIndexSampleHash(f *os.File, size int64, head []byte) string {
	_ = head
	digest, _ := computeIndexSourceHashContext(context.Background(), f, size)
	return digest
}

// computeIndexSourceHashContext fingerprints the complete retained source.
// Size/mtime plus head/tail samples are not sufficient for exact sparse
// anchors: a middle-only rewrite with restored metadata must invalidate them.
func computeIndexSourceHashContext(ctx context.Context, f *os.File, size int64) (string, error) {
	if f == nil {
		return "", errors.New("index-cache source is required")
	}
	if size < 0 {
		return "", errors.New("index-cache source size is negative")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hash := sha256.New()
	buffer := make([]byte, indexCacheFingerprintChunkSize)
	for offset := int64(0); offset < size; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		want := int64(len(buffer))
		if remaining := size - offset; want > remaining {
			want = remaining
		}
		n, readErr := f.ReadAt(buffer[:int(want)], offset)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
			offset += int64(n)
		}
		if n != int(want) {
			if readErr == nil {
				readErr = io.ErrUnexpectedEOF
			}
			return "", fmt.Errorf("index-cache fingerprint read %d of %d bytes: %w", n, want, readErr)
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", readErr
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// The cache needs to identify the exact source without storing its path or
// exposing a raw content digest shared by copies at unrelated locations.
func indexFingerprint(path, digest string) string {
	sum := sha256.Sum256([]byte("novera-index-v2\x00" + path + "\x00" + digest))
	return hex.EncodeToString(sum[:])
}

// Reject incompatible metadata and structurally invalid anchors before
// fingerprinting a potentially huge source. Never trust metadata alone.
func loadIndexCacheSnapshot(path string, size int64, modTime time.Time, expectedStride int64, fingerprint func() (string, error)) (lineindex.Snapshot, bool, error) {
	epoch := indexCacheEpoch.Load()
	if !persistentIndexCacheEnabled() {
		return lineindex.Snapshot{}, false, nil
	}
	canonical := indexCachePath(path)
	for _, candidate := range indexCacheReadPaths(path) {
		data, err := persistfile.Read(candidate, maxIndexCacheFileSize)
		if err != nil {
			continue
		}
		var cache indexCacheFile
		if err := json.Unmarshal(data, &cache); err != nil {
			continue
		}
		legacy := cache.Version == legacyIndexCacheVersion
		if (legacy && cache.Path != path) ||
			(!legacy && (cache.Version != indexCacheVersion || cache.Path != "")) ||
			cache.Size != size ||
			cache.ModTimeUnixNano != modTime.UnixNano() ||
			!isIndexDigest(cache.SampleHash) ||
			cache.Index.EveryLines != expectedStride ||
			!cache.Index.Done {
			continue
		}
		if err := lineindex.ValidateSnapshot(cache.Index, size); err != nil {
			continue
		}
		digest, err := fingerprint()
		if err != nil {
			return lineindex.Snapshot{}, false, err
		}
		expected := digest
		if !legacy {
			expected = indexFingerprint(path, digest)
		}
		if cache.SampleHash != expected || !persistentIndexCacheEnabled() || epoch != indexCacheEpoch.Load() {
			continue
		}
		if canonical != "" && (candidate != canonical || legacy) {
			// Regenerate from validated fields only. Preserve legacy inputs
			// and never copy a plaintext path to a new cache.
			_ = publishIndexCache(canonical, path, size, modTime, digest, cache.Index, candidate == canonical, epoch)
		}
		return cache.Index, true, nil
	}
	return lineindex.Snapshot{}, false, nil
}

func indexCacheReadPaths(path string) []string {
	central := indexCachePath(path)
	var candidates []string
	if central != "" {
		candidates = append(candidates, central)
	}
	if legacyCentral, ok := legacyCentralIndexCachePath(path); ok {
		candidates = appendUniquePath(candidates, legacyCentral)
	}
	candidates = appendUniquePath(candidates, legacyIndexCachePath(path))
	return candidates
}

func appendUniquePath(paths []string, candidate string) []string {
	for _, existing := range paths {
		if filepath.Clean(existing) == filepath.Clean(candidate) {
			return paths
		}
	}
	return append(paths, candidate)
}

// Clearing and disabling are publication barriers, including for a scan
// already running when the user changes the preference.
var indexCachePublication sync.Mutex
var indexCacheEpoch atomic.Uint64

func saveIndexCache(path string, size int64, modTime time.Time, sampleHash string, idx *lineindex.Index) error {
	return publishIndexCache(indexCachePath(path), path, size, modTime, sampleHash, idx.Snapshot(), true, indexCacheEpoch.Load())
}

func publishIndexCache(cachePath, path string, size int64, modTime time.Time, digest string, snapshot lineindex.Snapshot, overwrite bool, epoch uint64) error {
	if cachePath == "" || !snapshot.Done || !persistentIndexCacheEnabled() || epoch != indexCacheEpoch.Load() {
		return nil
	}
	data, err := json.Marshal(indexCacheFile{
		Version:         indexCacheVersion,
		Size:            size,
		ModTimeUnixNano: modTime.UnixNano(),
		SampleHash:      indexFingerprint(path, digest),
		Index:           snapshot,
	})
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > maxIndexCacheFileSize {
		return errors.New("line index exceeds the persistent cache limit")
	}
	indexCachePublication.Lock()
	defer indexCachePublication.Unlock()
	if !persistentIndexCacheEnabled() || epoch != indexCacheEpoch.Load() {
		return nil
	}
	fits, err := fitsIndexBudget(cachePath, int64(len(data)), maxSavedIndexes, maxSavedIndexBytes)
	if err != nil || !fits {
		return err
	}
	// Managed cache replacement does not use export recovery artifacts.
	// Keep no-clobber publication for migrations into a missing destination.
	if overwrite {
		return persistfile.WriteAtomic(cachePath, data, 0o600)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		return err
	}
	_, err = fileio.WriteFileAtomic(cachePath, data, fileio.AtomicWriteOptions{
		Mode:       0o600,
		Overwrite:  overwrite,
		TempSuffix: "." + rand.Text() + ".tmp",
	})
	return err
}
