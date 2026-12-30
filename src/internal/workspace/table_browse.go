package workspace

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// tableIndex is a sparse index of a CSV/TSV file: the total data-row count plus
// the byte offset of every indexStep-th data row, so random windows can seek
// near the target instead of scanning from the start. XLSX has no offsets.
type tableIndex struct {
	key     string // rel|fileSig|delimiter
	header  []string
	delim   string
	sheet   string
	comma   rune
	rows    int64   // data rows (excludes the header)
	offsets []int64 // byte offset of data row i*indexStep (CSV/TSV only)
	step    int
}

const indexStep = 2000

// dropTableIndex clears the cached row index. Caller must hold tableMu.
func (s *Service) dropTableIndex() { s.tableIdx = nil }

// browseCursor keeps one streaming reader open between sequential browse pages so
// paging a large file doesn't re-open + re-skip from the start each time
// (borrowed from Quarry's window-continuation approach).
type browseCursor struct {
	rel              string
	readerID         string
	columnsTruncated bool
	key              string // rel|fileSig|delimiter
	offset           int    // data rows already consumed past the header
	header           []string
	it               *tableIter
	pending          []string // one parsed row held when the prior page hit its byte budget
}

// CloseTable releases only the browse reader held by this page. A delayed
// teardown cannot close a newer lease, even when the same file is reopened.
func (s *Service) CloseTable(rel, readerID string) {
	s.tableMu.Lock()
	defer s.tableMu.Unlock()
	if cur := s.browseCur; readerID != "" && cur != nil && cur.rel == rel && cur.readerID == readerID {
		s.dropBrowseCursor()
	}
}

// releaseEntryReader releases a held table before Explorer renames or removes
// that entry or one of its parents. An unrelated table keeps its lease.
func (s *Service) releaseEntryReader(rel string) {
	s.tableMu.Lock()
	defer s.tableMu.Unlock()
	if cur := s.browseCur; cur != nil && (cur.rel == rel || strings.HasPrefix(cur.rel, rel+"/")) {
		s.dropBrowseCursor()
	}
}

// dropBrowseCursor closes and clears the browse cursor. Caller must hold tableMu.
func (s *Service) dropBrowseCursor() {
	if s.browseCur != nil {
		s.browseCur.it.close()
		s.browseCur = nil
	}
}

// tableBrowse streams just the [offset, offset+limit) window off disk (plus a
// one-row peek for HasMore); TotalRows stays -1 since we never scan the whole file.
func (s *Service) tableBrowse(ctx context.Context, root string, generation uint64, abs, rel, delim string, offset, limit int, out TablePage) (TablePage, error) {
	key := fmt.Sprintf("%d|%s|%s|%s", generation, abs, fileSig(abs), delim)

	s.tableMu.Lock()
	if err := s.checkTableScan(ctx, root, generation); err != nil {
		s.tableMu.Unlock()
		return TablePage{}, err
	}
	// Transfer exclusive ownership to this request. Close and Open may
	// invalidate it while disk reads run, without waiting on tableMu.
	cur, idx := s.browseCur, s.tableIdx
	s.browseCur = nil
	s.browseSequence++
	sequence := s.browseSequence
	s.tableMu.Unlock()
	if cur == nil || cur.key != key || cur.offset != offset {
		// Can't resume (different file/delimiter, or a non-sequential jump).
		if cur != nil {
			cur.it.close()
		}
		var header []string
		var it *tableIter
		var skip int
		if idx != nil && idx.key == key && len(idx.offsets) > 0 && offset > 0 {
			// Seek near the target using the sparse index, then skip the remainder
			// — a random jump no longer rescans from the start of the file.
			stepIdx := offset / idx.step
			if stepIdx >= len(idx.offsets) {
				stepIdx = len(idx.offsets) - 1
			}
			var err error
			it, err = openCSVIterAt(abs, idx.comma, idx.offsets[stepIdx])
			if err != nil {
				return TablePage{}, err
			}
			it.sheet, it.delim = idx.sheet, idx.delim
			header = idx.header
			skip = offset - stepIdx*idx.step
		} else {
			var err error
			header, it, err = openTableIter(abs, rel, delim)
			if err != nil {
				return TablePage{}, err
			}
			skip = offset
		}
		for i := 0; i < skip; i++ {
			if err := s.checkTableScan(ctx, root, generation); err != nil {
				it.close()
				return TablePage{}, err
			}
			_, ok, e := it.next()
			if e != nil {
				it.close()
				return TablePage{}, e
			}
			if !ok { // offset past EOF
				out.Sheet = it.sheet
				out.Delimiter = it.delim
				out.Columns = clampCols(header)
				out.ColumnsTruncated = len(header) > len(out.Columns)
				if len(out.Columns) == 0 {
					out.Message = "No columns found in the leading rows."
				}
				it.close()
				if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
					return TablePage{}, err
				}
				return out, nil
			}
		}
		cur = &browseCursor{key: key, offset: offset, header: header, it: it}
	}

	it := cur.it
	installed := false
	defer func() {
		if !installed {
			it.close()
		}
	}()
	out.Sheet = it.sheet
	out.Delimiter = it.delim
	out.Columns = clampCols(cur.header)
	out.ColumnsTruncated = len(cur.header) > len(out.Columns) || cur.columnsTruncated
	ncols := len(out.Columns)
	pageBytes, err := tableRowBytes(out.Columns)
	if err != nil {
		return TablePage{}, err
	}
	if pageBytes > tablePageMaxBytes {
		return TablePage{}, errors.New("table header exceeds the page byte budget")
	}
	for len(out.Rows) < limit {
		if err := s.checkTableScan(ctx, root, generation); err != nil {
			return TablePage{}, err
		}
		var row []string
		if cur.pending != nil {
			row = cur.pending
			cur.pending = nil
		} else {
			rec, ok, e := it.next()
			if e != nil {
				return TablePage{}, e
			}
			if !ok {
				break
			}
			if len(rec) > ncols {
				cur.columnsTruncated, out.ColumnsTruncated = true, true
			}
			row = normalizeRow(rec, ncols)
		}
		rowBytes, err := tableRowBytes(row)
		if err != nil {
			return TablePage{}, err
		}
		if pageBytes+rowBytes > tablePageMaxBytes {
			if len(out.Rows) == 0 {
				return TablePage{}, fmt.Errorf("table row %d cannot fit beside the header within the page byte budget", offset+1)
			}
			cur.pending = row
			out.HasMore = true
			break
		}
		out.Rows = append(out.Rows, row)
		pageBytes += rowBytes
	}
	cur.offset += len(out.Rows)
	out.HasMore = out.HasMore || len(out.Rows) == limit
	if ncols == 0 {
		out.Message = "No columns found in the leading rows."
		if len(out.Rows) == 0 {
			out.Message = "Empty file."
		}
	}
	s.tableMu.Lock()
	defer s.tableMu.Unlock()
	if err := s.checkTableScan(ctx, root, generation); err != nil {
		return TablePage{}, err
	}
	if out.HasMore && s.browseSequence == sequence {
		cur.rel = rel
		cur.readerID = strconv.FormatUint(sequence, 10)
		out.ReaderID = cur.readerID
		s.browseCur = cur
		installed = true
	}
	return out, nil
}

func (s *Service) checkTableScan(ctx context.Context, root string, generation uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.validateWorkspaceSnapshot(root, generation)
}
