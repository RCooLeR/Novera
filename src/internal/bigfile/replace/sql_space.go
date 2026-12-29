package replace

import (
	"fmt"
	"io"
	"path/filepath"
)

// SQLSpaceWriter checks the actual expansion in bounded increments. A plain
// find-count estimate cannot predict escaping or serialization overhead.
type SQLSpaceWriter struct {
	dst       io.Writer
	dir       string
	remaining uint64
}

func NewSQLSpaceWriter(dst io.Writer, path string) (*SQLSpaceWriter, error) {
	w := &SQLSpaceWriter{dst: dst, dir: filepath.Dir(path)}
	if err := w.reserve(1); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *SQLSpaceWriter) reserve(n uint64) error {
	available, err := availableDiskBytes(w.dir)
	if err != nil {
		return fmt.Errorf("check free space for SQL output: %w", err)
	}
	if available <= uint64(defaultSpaceSafetyBytes) || available-uint64(defaultSpaceSafetyBytes) < n {
		return fmt.Errorf("insufficient space for SQL output while keeping %d MiB free", defaultSpaceSafetyBytes>>20)
	}
	w.remaining = available - uint64(defaultSpaceSafetyBytes)
	if limit := max(n, 32<<20); w.remaining > limit {
		w.remaining = limit
	}
	return nil
}

func (w *SQLSpaceWriter) Write(p []byte) (int, error) {
	if uint64(len(p)) > w.remaining {
		if err := w.reserve(uint64(len(p))); err != nil {
			return 0, err
		}
	}
	n, err := w.dst.Write(p)
	w.remaining -= uint64(n)
	return n, err
}
