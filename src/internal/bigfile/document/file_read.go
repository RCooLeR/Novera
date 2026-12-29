package document

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const defaultReadRangeMaxBytes = 64 * 1024 * 1024

var ErrReadRangeTooLarge = errors.New("document read range exceeds maximum bounded read")
var ErrSourceChanged = errors.New("opened source changed during the operation")

func (d *FileDocument) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if err := d.beginRead(); err != nil {
		return 0, err
	}
	defer d.endRead()
	return d.file.ReadAt(p, off)
}

// ReadAtValidated performs one positional read bracketed by retained-handle
// and pathname identity checks. It is intended for user-visible scans whose
// result must not describe a source that visibly changed during the read.
func (d *FileDocument) ReadAtValidated(p []byte, off int64) (int, error) {
	if err := d.beginRead(); err != nil {
		return 0, err
	}
	defer d.endRead()
	if off < 0 {
		return 0, errors.New("negative read offset")
	}
	if err := d.validateHandleStateLocked(); err != nil {
		return 0, err
	}
	n, readErr := d.file.ReadAt(p, off)
	if stateErr := d.validateHandleStateLocked(); stateErr != nil {
		return 0, stateErr
	}
	return n, readErr
}

// ReadRange reads [start, end) with bounds checks.
func (d *FileDocument) ReadRange(start, end int64) ([]byte, error) {
	return d.ReadRangeWithLimit(start, end, defaultReadRangeMaxBytes)
}

// ReadRangeWithLimit reads [start, end) after the caller proves the requested
// byte window is within a feature-specific memory budget.
func (d *FileDocument) ReadRangeWithLimit(start, end int64, maxBytes int64) ([]byte, error) {
	if err := d.beginRead(); err != nil {
		return nil, err
	}
	defer d.endRead()

	if start < 0 {
		start = 0
	}
	if start > d.size {
		start = d.size
	}
	if end > d.size {
		end = d.size
	}
	if end < start {
		end = start
	}
	if maxBytes <= 0 {
		maxBytes = defaultReadRangeMaxBytes
	}
	if end-start > maxBytes {
		return nil, fmt.Errorf("%w: range %d > limit %d", ErrReadRangeTooLarge, end-start, maxBytes)
	}
	if err := d.validateHandleStateLocked(); err != nil {
		if d.cache != nil {
			d.cache.clear()
		}
		return nil, err
	}

	if d.cache == nil {
		buf := make([]byte, end-start)
		n, err := d.file.ReadAt(buf, start)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if n != len(buf) {
			return nil, io.ErrUnexpectedEOF
		}
		if err := d.validateHandleStateLocked(); err != nil {
			return nil, err
		}
		return buf, nil
	}
	buf, err := d.cache.readRange(start, end, d.readChunkLocked)
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) != end-start {
		return nil, io.ErrUnexpectedEOF
	}
	if err := d.validateHandleStateLocked(); err != nil {
		d.cache.clear()
		return nil, err
	}
	return buf, nil
}

func (d *FileDocument) validateHandleStateLocked() error {
	openedInfo, err := d.file.Stat()
	if err != nil {
		return err
	}
	if openedInfo.Size() != d.size || !openedInfo.ModTime().Equal(d.mtime) {
		return fmt.Errorf(
			"%w: opened size=%d mtime=%s, current size=%d mtime=%s",
			ErrSourceChanged,
			d.size,
			d.mtime.UTC().Format(time.RFC3339Nano),
			openedInfo.Size(),
			openedInfo.ModTime().UTC().Format(time.RFC3339Nano),
		)
	}
	pathInfo, err := os.Stat(d.path)
	if err != nil {
		return fmt.Errorf("%w: inspect current source path: %v", ErrSourceChanged, err)
	}
	if !pathInfo.Mode().IsRegular() || !os.SameFile(openedInfo, pathInfo) {
		return fmt.Errorf("%w: current source path no longer names the opened regular file", ErrSourceChanged)
	}
	if pathInfo.Size() != d.size || !pathInfo.ModTime().Equal(d.mtime) {
		return fmt.Errorf(
			"%w: path size=%d mtime=%s, opened size=%d mtime=%s",
			ErrSourceChanged,
			pathInfo.Size(),
			pathInfo.ModTime().UTC().Format(time.RFC3339Nano),
			d.size,
			d.mtime.UTC().Format(time.RFC3339Nano),
		)
	}
	return nil
}

// ValidateUnchanged checks that the retained descriptor and its current path
// still identify the regular file generation captured at open.
func (d *FileDocument) ValidateUnchanged() error {
	if err := d.beginRead(); err != nil {
		return err
	}
	defer d.endRead()
	return d.validateHandleStateLocked()
}

func (d *FileDocument) readChunkLocked(start int64, size int) ([]byte, error) {
	if start < 0 {
		start = 0
	}
	if start >= d.size {
		return nil, nil
	}
	end := start + int64(size)
	if end > d.size {
		end = d.size
	}
	if end < start {
		end = start
	}

	buf := make([]byte, end-start)
	n, err := d.file.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if n != len(buf) {
		return nil, io.ErrUnexpectedEOF
	}
	return buf, nil
}
