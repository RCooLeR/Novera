package document

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"novera/internal/bigfile/lineindex"
	"novera/internal/bigfile/regularfile"
)

const openSampleSize = 1024 * 1024

// A cache hit requires a full-source digest before its sparse anchors can be
// trusted. Keep that work bounded during OpenFile; larger sources defer both
// the digest and cache hydration until StartIndexing is requested explicitly.
const synchronousIndexCacheMaxSourceSize = 16 << 20

var errDocumentClosed = errors.New("document is closed")

type OpenStage string

const (
	OpenStageOpening            OpenStage = "opening"
	OpenStageStat               OpenStage = "stat"
	OpenStageMetadataSample     OpenStage = "metadata-sample"
	OpenStageIndexCacheCheck    OpenStage = "index-cache-check"
	OpenStageIndexCacheLoaded   OpenStage = "index-cache-loaded"
	OpenStageIndexCacheDeferred OpenStage = "index-cache-deferred"
	OpenStageMetadataDetected   OpenStage = "metadata-detected"
	OpenStageReady              OpenStage = "ready"
)

type OpenOptions struct {
	Progress func(OpenProgress)
}

type OpenProgress struct {
	Stage       OpenStage
	Path        string
	Size        int64
	SampleBytes int
	CacheLoaded bool
}

// FileDocument exposes a huge file through bounded reads.
type FileDocument struct {
	path  string
	file  *os.File
	size  int64
	mtime time.Time
	meta  Metadata
	idx   *lineindex.Index
	cache *chunkCache

	aliasPath    string
	hasLinks     bool
	deferIndex   bool
	indexWork    sync.Mutex
	indexStateMu sync.Mutex
	indexErr     error

	indexSampleHashMu sync.Mutex
	indexSampleHash   string

	priorityMu       sync.Mutex
	priorityWindowLo int64
	priorityWindowHi int64
	priorityRequests chan int64
	priorityDone     chan struct{}
	priorityOnce     sync.Once
	priorityWG       sync.WaitGroup

	lifecycleMu sync.RWMutex
	closed      bool

	exactMemoMu        sync.Mutex
	exactOffsetMemo    exactOffsetLineMemo
	exactLineStartMemo exactLineStartMemo
	lineScan           lineScanContinuation
}

// OpenFile opens a file without reading it fully.
func OpenFile(path string) (*FileDocument, error) {
	return OpenFileWithOptions(path, OpenOptions{})
}

// OpenFileContext opens a file without reading it fully and stops at bounded
// open-stage boundaries when the caller cancels the operation.
func OpenFileContext(ctx context.Context, path string) (*FileDocument, error) {
	return OpenFileContextWithOptions(ctx, path, OpenOptions{})
}

// OpenFileWithOptions opens a file without reading it fully and reports bounded
// metadata/cache stages for UI status and future async orchestration.
func OpenFileWithOptions(path string, options OpenOptions) (*FileDocument, error) {
	return OpenFileContextWithOptions(context.Background(), path, options)
}

// OpenFileContextWithOptions opens a file without reading it fully and reports
// bounded metadata/cache stages for UI status and async orchestration.
func OpenFileContextWithOptions(ctx context.Context, path string, options OpenOptions) (*FileDocument, error) {
	return openFile(ctx, path, options, "", nil)
}

// OpenFileForViewer opens a read-only interpretation of the source. A non-nil
// previous identity denotes a refresh that may retain a compatible override.
func OpenFileForViewer(path, encoding string, previous os.FileInfo) (*FileDocument, error) {
	return openFile(context.Background(), path, OpenOptions{}, encoding, previous)
}

func openFile(ctx context.Context, path string, options OpenOptions, encoding string, previous os.FileInfo) (*FileDocument, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := func(progress OpenProgress) {
		if options.Progress != nil {
			if progress.Path == "" {
				progress.Path = path
			}
			options.Progress(progress)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	report(OpenProgress{Stage: OpenStageOpening})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := regularfile.Open(path)
	if err != nil {
		return nil, err
	}
	deferIndex := deferIndexForSource(f)
	if !deferIndex {
		f = applyReadHint(f, path)
	}
	closeOnError := func(err error) (*FileDocument, error) {
		_ = f.Close()
		return nil, err
	}

	report(OpenProgress{Stage: OpenStageStat})
	if err := ctx.Err(); err != nil {
		return closeOnError(err)
	}
	st, err := f.Stat()
	if err != nil {
		return closeOnError(err)
	}
	if err := ctx.Err(); err != nil {
		return closeOnError(err)
	}

	report(OpenProgress{Stage: OpenStageMetadataSample, Size: st.Size()})
	if err := ctx.Err(); err != nil {
		return closeOnError(err)
	}
	sample, err := readSample(f, st.Size(), openSampleSize)
	if err != nil {
		return closeOnError(err)
	}
	if err := ctx.Err(); err != nil {
		return closeOnError(err)
	}

	meta := detectMetadata(path, st.Size(), sample)
	if encoding != "" && (previous == nil || os.SameFile(previous, st)) {
		if err := applyViewerEncoding(&meta, encoding, sample); err != nil && previous == nil {
			return closeOnError(err)
		}
	}
	sampleHash := ""
	idx := lineindex.New(lineindex.EveryLinesForSize(st.Size()))
	if !deferIndex && meta.EncodingOverride == "" && shouldLoadIndexCacheSynchronously(st.Size()) {
		report(OpenProgress{Stage: OpenStageIndexCacheCheck, Size: st.Size(), SampleBytes: len(sample)})
		if err := ctx.Err(); err != nil {
			return closeOnError(err)
		}
		cached, ok, err := loadIndexCacheSnapshot(path, st.Size(), st.ModTime(), idx.EveryLines, func() (string, error) {
			if sampleHash == "" {
				sampleHash, err = computeIndexSourceHashContext(ctx, f, st.Size())
				if err != nil {
					return "", err
				}
			}
			after, err := f.Stat()
			if err != nil {
				return "", err
			}
			if st.Size() != after.Size() || !st.ModTime().Equal(after.ModTime()) || !os.SameFile(st, after) {
				return "", ErrSourceChanged
			}
			return sampleHash, ctx.Err()
		})
		if err != nil {
			return closeOnError(err)
		}
		if ok && idx.RestoreSnapshotOwned(cached) == nil {
			report(OpenProgress{Stage: OpenStageIndexCacheLoaded, Size: st.Size(), SampleBytes: len(sample), CacheLoaded: true})
		}
	} else {
		report(OpenProgress{Stage: OpenStageIndexCacheDeferred, Size: st.Size(), SampleBytes: len(sample)})
	}
	if err := ctx.Err(); err != nil {
		return closeOnError(err)
	}

	report(OpenProgress{Stage: OpenStageMetadataDetected, Size: st.Size(), SampleBytes: len(sample)})
	if err := ctx.Err(); err != nil {
		return closeOnError(err)
	}
	aliasPath, hasLinks := sourceAlias(f)
	doc := &FileDocument{
		aliasPath:        aliasPath,
		hasLinks:         hasLinks,
		path:             path,
		file:             f,
		size:             st.Size(),
		mtime:            st.ModTime(),
		meta:             meta,
		idx:              idx,
		deferIndex:       deferIndex,
		indexSampleHash:  sampleHash,
		priorityRequests: make(chan int64, 1),
		priorityDone:     make(chan struct{}),
		cache: newChunkCache(
			defaultChunkCacheChunkSize,
			currentCacheMaxBytes(),
		),
	}

	report(OpenProgress{Stage: OpenStageReady, Size: st.Size(), SampleBytes: len(sample), CacheLoaded: idx.Done()})
	return doc, nil
}

func shouldLoadIndexCacheSynchronously(sourceSize int64) bool {
	return sourceSize <= synchronousIndexCacheMaxSourceSize
}

func (d *FileDocument) hydrateIndexCache(ctx context.Context) bool {
	if d == nil || d.idx == nil || d.idx.Done() {
		return false
	}
	cached, ok, err := loadIndexCacheSnapshot(d.path, d.size, d.mtime, d.idx.EveryLines, func() (string, error) {
		digest, err := d.ensureIndexSampleHash(ctx)
		if err != nil {
			return "", err
		}
		return digest, d.ValidateUnchanged()
	})
	if err != nil || !ok {
		return false
	}
	if err := d.ValidateUnchanged(); err != nil {
		return false
	}
	return d.idx.RestoreSnapshotOwned(cached) == nil
}

func (d *FileDocument) ensureIndexSampleHash(ctx context.Context) (string, error) {
	if d == nil {
		return "", errDocumentClosed
	}
	d.indexSampleHashMu.Lock()
	defer d.indexSampleHashMu.Unlock()
	if d.indexSampleHash != "" {
		return d.indexSampleHash, nil
	}
	f, err := d.openIndexSource(ctx)
	if err != nil {
		return "", err
	}
	defer f.Close()
	digest, err := computeIndexSourceHashContext(ctx, f, d.size)
	if err != nil {
		return "", err
	}
	d.indexSampleHash = digest
	return d.indexSampleHash, nil
}

// CanShareIdentity supplements os.SameFile with platform-specific checks
// captured during open. Registry admission must perform no additional I/O.
func (d *FileDocument) CanShareIdentity(other *FileDocument) bool {
	return d.aliasPath == other.aliasPath || (d.hasLinks && other.hasLinks)
}

func (d *FileDocument) Path() string {
	return d.path
}

func (d *FileDocument) Size() int64 {
	return d.size
}

func (d *FileDocument) Metadata() Metadata {
	return d.meta
}

func (d *FileDocument) IndexProgress() lineindex.Progress {
	return d.idx.Progress()
}

func (d *FileDocument) StartIndexing(ctx context.Context) (err error) {
	d.indexWork.Lock()
	defer d.indexWork.Unlock()
	defer func() { d.recordIndexError(err) }()
	if d.idx.Done() {
		return nil
	}
	if d.meta.EncodingOverride == "" && !shouldLoadIndexCacheSynchronously(d.size) && d.hydrateIndexCache(ctx) {
		return nil
	}
	return d.buildIndex(ctx)
}

// ClampOffset normalizes an offset into the document byte range.
func (d *FileDocument) ClampOffset(offset int64) int64 {
	if offset < 0 {
		return 0
	}
	if offset > d.size {
		return d.size
	}
	return offset
}

func (d *FileDocument) Close() error {
	d.lifecycleMu.Lock()
	if d.closed || d.file == nil {
		d.lifecycleMu.Unlock()
		return nil
	}
	d.closed = true
	close(d.priorityDone)
	d.lifecycleMu.Unlock()

	d.priorityWG.Wait()
	drainPriorityIndexRequests(d.priorityRequests)

	d.lifecycleMu.Lock()
	defer d.lifecycleMu.Unlock()
	if d.file == nil {
		return nil
	}
	err := d.file.Close()
	d.file = nil
	return err
}

func (d *FileDocument) beginRead() error {
	if d == nil {
		return errDocumentClosed
	}
	d.lifecycleMu.RLock()
	if d.closed || d.file == nil {
		d.lifecycleMu.RUnlock()
		return errDocumentClosed
	}
	return nil
}

func (d *FileDocument) endRead() {
	d.lifecycleMu.RUnlock()
}

func (d *FileDocument) isClosed() bool {
	if d == nil {
		return true
	}
	d.lifecycleMu.RLock()
	defer d.lifecycleMu.RUnlock()
	return d.closed || d.file == nil
}

func readSample(f *os.File, size int64, max int64) ([]byte, error) {
	if size <= 0 {
		return nil, nil
	}
	if size < max {
		max = size
	}
	buf := make([]byte, max)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}
