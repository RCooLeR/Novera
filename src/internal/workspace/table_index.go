package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"novera/internal/bigfile/plugins/csv"
	"novera/internal/paths"
)

// fileSig is a cheap content-change token (size + mtime) for cache/cursor keys.
func fileSig(abs string) string {
	if st, e := os.Stat(abs); e == nil {
		return fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
	}
	return "?"
}

// TableInfoResult reports a tabular file's data-row count (for the virtual
// scrollbar) and whether a sparse offset index is available (fast random jumps).
type TableInfoResult struct {
	Rows    int64 `json:"rows"`    // data rows (excludes the header)
	Indexed bool  `json:"indexed"` // sparse byte-offset index built (CSV/TSV)
}

// TableInfo counts the data rows of a tabular file and (for CSV/TSV) builds a
// sparse row->byte-offset index, cached per file+delimiter. It's meant to be
// called in the background after a file opens: browsing works immediately and
// the true total / fast jumps light up once this returns.
func (s *Service) TableInfo(ctx context.Context, rel, delimiter string) (TableInfoResult, error) {
	ctx, finish, root, generation := s.beginOperation(ctx)
	defer finish()
	return s.tableInfoAtSnapshot(ctx, root, generation, rel, delimiter)
}

func (s *Service) tableInfoAtSnapshot(ctx context.Context, root string, generation uint64, rel, delimiter string) (TableInfoResult, error) {
	if err := ctx.Err(); err != nil {
		return TableInfoResult{}, err
	}
	abs, err := paths.Resolve(root, rel)
	if err != nil {
		return TableInfoResult{}, err
	}
	key := fmt.Sprintf("%d|%s|%s|%s", generation, abs, fileSig(abs), delimiter)

	s.tableMu.Lock()
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		s.tableMu.Unlock()
		return TableInfoResult{}, err
	}
	if s.tableIdx != nil && s.tableIdx.key == key {
		idx := s.tableIdx
		s.tableMu.Unlock()
		return TableInfoResult{Rows: idx.rows, Indexed: len(idx.offsets) > 0}, nil
	}
	s.tableMu.Unlock()

	header, it, err := openTableIter(abs, rel, delimiter)
	if err != nil {
		return TableInfoResult{}, err
	}
	boundedHeader := clampCols(header)
	headerBytes, err := tableRowBytes(boundedHeader)
	if err != nil {
		it.close()
		return TableInfoResult{}, err
	}
	if headerBytes > tablePageMaxBytes {
		it.close()
		return TableInfoResult{}, errors.New("table header exceeds the page byte budget")
	}
	idx := &tableIndex{key: key, header: boundedHeader, delim: it.delim, sheet: it.sheet, step: indexStep}

	ext := strings.ToLower(filepath.Ext(rel))
	if ext == ".csv" || ext == ".tsv" {
		it.close() // header captured; the index scan re-reads via a byte scanner
		idx.comma, _ = resolveDelimiter(it.delim, ext, nil)
		rows, offsets, serr := scanCSVRows(ctx, abs, idx.comma)
		if serr != nil {
			return TableInfoResult{}, serr
		}
		idx.rows, idx.offsets = rows, offsets
	} else {
		// XLSX: count by streaming the already-open iterator (no random-seek index).
		var n int64
		for {
			if err := s.checkTableScan(ctx, root, generation); err != nil {
				it.close()
				return TableInfoResult{}, err
			}
			_, ok, e := it.next()
			if e != nil {
				it.close()
				return TableInfoResult{}, e
			}
			if !ok {
				break
			}
			n++
		}
		it.close()
		idx.rows = n
	}

	if err := s.installTableIndex(root, generation, idx); err != nil {
		return TableInfoResult{}, err
	}
	return TableInfoResult{Rows: idx.rows, Indexed: len(idx.offsets) > 0}, nil
}

func (s *Service) installTableIndex(root string, generation uint64, idx *tableIndex) error {
	s.tableMu.Lock()
	defer s.tableMu.Unlock()
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return err
	}
	s.tableIdx = idx
	return nil
}

// scanCSVRows counts data rows and records the byte offset of every
// indexStep-th row using the same bounded parser as browsing. InputOffset
// accounts for a skipped BOM as well as quoted newlines.
func scanCSVRows(ctx context.Context, abs string, comma rune) (rows int64, offsets []int64, err error) {
	f, err := os.Open(abs)
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	r, err := csv.NewGridReader(contextReader{ctx: ctx, r: f}, comma, 0)
	if err != nil {
		return 0, nil, err
	}
	if _, err := r.Read(); err != nil {
		if err == io.EOF {
			return 0, nil, nil
		}
		return 0, nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		rowOffset := r.InputOffset()
		_, rerr := r.Read()
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return 0, nil, rerr
		}
		if rows%indexStep == 0 {
			offsets = append(offsets, rowOffset)
		}
		rows++
	}
	return rows, offsets, nil
}

// openCSVIterAt opens a CSV/TSV reader positioned at byteOffset (a record start),
// for index-seeked random windows. No header is read at this position.
func openCSVIterAt(abs string, comma rune, byteOffset int64) (*tableIter, error) {
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(byteOffset, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	r, err := csv.NewGridReader(f, comma, byteOffset)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &tableIter{next: csvNext(r), close: func() { _ = f.Close() }}, nil
}
