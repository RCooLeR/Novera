package manualedit

import (
	"context"
	"errors"
	"fmt"
	"io"

	"novera/internal/bigfile/document"
)

func (pt *PieceTable) WriteTo(ctx context.Context, src document.ReaderAtSize, dst syncWriter, opts WriteOptions) (int64, error) {
	if pt == nil {
		return 0, errors.New("piece table is required")
	}
	if src == nil {
		return 0, errors.New("source document is required")
	}
	if dst == nil {
		return 0, errors.New("destination is required")
	}

	total := pt.size
	var written int64
	buf := make([]byte, 1024*1024)

	for _, current := range pt.pieces {
		select {
		case <-ctx.Done():
			return written, ctx.Err()
		default:
		}

		switch current.source {
		case pieceOriginal:
			reader := io.NewSectionReader(src, current.start, current.length)
			var pieceWritten int64
			for {
				select {
				case <-ctx.Done():
					return written, ctx.Err()
				default:
				}

				n, readErr := reader.Read(buf)
				if n > 0 {
					w, writeErr := dst.Write(buf[:n])
					written += int64(w)
					pieceWritten += int64(w)
					if opts.Progress != nil {
						opts.Progress(Progress{BytesWritten: written, BytesTotal: total})
					}
					if writeErr != nil {
						return written, writeErr
					}
					if w != n {
						return written, io.ErrShortWrite
					}
				}
				if errors.Is(readErr, io.EOF) {
					break
				}
				if readErr != nil {
					return written, readErr
				}
			}
			// A short read means the source shrank/was replaced since staging, so
			// the offsets we're copying no longer reference the bytes we expect.
			// Fail loudly instead of silently writing a truncated/misaligned copy.
			if pieceWritten != current.length {
				return written, fmt.Errorf("source shrank during save (read %d of %d bytes at offset %d): %w",
					pieceWritten, current.length, current.start, ErrSourceModifiedDuringOperation)
			}
		case pieceAdded:
			start := current.start
			end := current.start + current.length
			for pos := start; pos < end; {
				select {
				case <-ctx.Done():
					return written, ctx.Err()
				default:
				}

				chunkEnd := pos + int64(len(buf))
				if chunkEnd > end {
					chunkEnd = end
				}
				w, err := dst.Write(pt.added[pos:chunkEnd])
				written += int64(w)
				if opts.Progress != nil {
					opts.Progress(Progress{BytesWritten: written, BytesTotal: total})
				}
				if err != nil {
					return written, err
				}
				if int64(w) != chunkEnd-pos {
					return written, io.ErrShortWrite
				}
				pos = chunkEnd
			}
		default:
			return written, errors.New("unknown piece source")
		}
	}

	return written, dst.Sync()
}

// ReadRange returns the transformed (edited) bytes in [start, end), reading
// original spans from src and added spans from the staging buffer. Used to
// render a window that reflects staged edits.
func (pt *PieceTable) ReadRange(src document.ReaderAtSize, start int64, end int64) ([]byte, error) {
	if pt == nil {
		return nil, errors.New("piece table is required")
	}
	if src == nil {
		return nil, errors.New("source document is required")
	}
	start = clamp64(start, 0, pt.size)
	end = clamp64(end, 0, pt.size)
	if end <= start {
		return []byte{}, nil
	}
	out := make([]byte, 0, end-start)
	cursor := int64(0)
	for _, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		cursor = pieceEnd
		if pieceEnd <= start || pieceStart >= end {
			continue
		}
		within := max64(start, pieceStart) - pieceStart
		n := min64(end, pieceEnd) - max64(start, pieceStart)
		switch current.source {
		case pieceOriginal:
			buf := make([]byte, n)
			if _, err := src.ReadAt(buf, current.start+within); err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			out = append(out, buf...)
		case pieceAdded:
			from := current.start + within
			out = append(out, pt.added[from:from+n]...)
		default:
			return nil, errors.New("unknown piece source")
		}
	}
	return out, nil
}
