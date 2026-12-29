package document

import (
	"context"
	"errors"
	"io"

	"novera/internal/bigfile/lineindex"
)

// IndexDeferred indicates that automatic full-file reads were withheld.
func (d *FileDocument) IndexDeferred() bool {
	return d.deferIndex && !d.idx.Done()
}

// IndexFailed distinguishes a stopped background scan from a running one.
func (d *FileDocument) IndexFailed() bool {
	d.indexStateMu.Lock()
	defer d.indexStateMu.Unlock()
	return d.indexErr != nil
}

func (d *FileDocument) recordIndexError(err error) {
	d.indexStateMu.Lock()
	d.indexErr = err
	d.indexStateMu.Unlock()
}

type indexProgressReader struct {
	reader io.Reader
	read   int64
	report func(int64)
}

func (r *indexProgressReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.read += int64(n)
		r.report(r.read)
	}
	return n, err
}

// ScanLineIndex builds an explicitly requested or retried index separately
// from the live one. A failed or cancelled attempt publishes no partial state.
// The caller owns the job's final cancellation and publication boundary.
func (d *FileDocument) ScanLineIndex(ctx context.Context, report func(int64), commit func(func() error) error) (err error) {
	if !d.indexWork.TryLock() {
		return errors.New("line indexing is already running")
	}
	defer d.indexWork.Unlock()
	if !d.IndexDeferred() && !d.IndexFailed() {
		return errors.New("line indexing is already running or complete")
	}
	defer func() { d.recordIndexError(err) }()
	if err := d.ValidateUnchanged(); err != nil {
		return err
	}
	f, err := d.openIndexSource(ctx)
	if err != nil {
		return err
	}
	defer f.Close()
	reader := &indexProgressReader{reader: io.NewSectionReader(f, 0, d.size), report: report}
	index := lineindex.New(d.idx.EveryLines)
	if err := index.BuildWithEncoding(ctx, reader, d.meta.Encoding); err != nil {
		return err
	}
	snapshot := index.Snapshot()
	if snapshot.Bytes != d.size {
		return io.ErrUnexpectedEOF
	}
	if err := d.ValidateUnchanged(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return commit(func() error { return d.idx.RestoreSnapshotOwned(snapshot) })
}
