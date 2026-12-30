package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"novera/internal/paths"
)

const (
	maxTableCols = 60
	// tablePageMax bounds how many rows one QueryTable call returns (payload cap).
	tablePageMax = 2000
	// tableResultCap bounds how many rows a filtered/sorted result holds in memory
	// (a sorted 2 GB file can't be fully materialised); beyond it, Capped is set.
	tableResultCap = 500_000
	// tableCellMaxBytes rejects a single decoded cell before it can be retained
	// in a cache or amplified across the renderer bridge.
	tableCellMaxBytes = 1 << 20 // 1 MiB
	// tableResultMaxBytes bounds the approximate retained string/slice payload of
	// one filtered or sorted cache entry independently of its row count.
	tableResultMaxBytes = 64 << 20 // 64 MiB
	// tablePageMaxBytes bounds one TablePage bridge payload. Paging can return
	// fewer than the requested row count when the byte budget is reached.
	tablePageMaxBytes = 16 << 20 // 16 MiB
	// maxXlsxBytes guards the on-disk size of an XLSX (a zip, so a decompression
	// bomb risk). CSV/TSV are streamed and have no size cap.
	maxXlsxBytes = 50 << 20 // 50 MiB
	// maxXlsxUncompressedBytes is an independent aggregate ceiling for all ZIP
	// entries. Excelize otherwise defaults to 16 GiB, so a small compressed
	// workbook could consume unreasonable disk/memory before table row caps act.
	maxXlsxUncompressedBytes = 256 << 20 // 256 MiB
	// maxXlsxXMLMemoryBytes keeps large worksheet/shared-string XML on an
	// Excelize temporary file rather than retaining it as one in-memory slice.
	maxXlsxXMLMemoryBytes = 16 << 20 // 16 MiB
	// maxXlsxArchiveEntries prevents a tiny workbook from amplifying into an
	// excessive central-directory/file object graph before row parsing begins.
	maxXlsxArchiveEntries = 8192
)

// IsTabular reports whether rel is a viewable tabular file.
func IsTabular(rel string) bool {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".csv", ".tsv", ".xlsx", ".xlsm":
		return true
	}
	return false
}

// TableQuery selects a window of a tabular file, optionally filtered/sorted over
// the WHOLE file. A blank filter and SortCol < 0 means plain windowed browsing
// (only the window is read off disk — no full scan).
type TableQuery struct {
	Offset    int    `json:"offset"`
	Limit     int    `json:"limit"`
	Filter    string `json:"filter"`    // case-insensitive substring across cells; "" = none
	SortCol   int    `json:"sortCol"`   // -1 = no sort
	SortDir   int    `json:"sortDir"`   // 1 asc, -1 desc
	Delimiter string `json:"delimiter"` // "" = auto-detect; else comma|semicolon|tab|pipe (CSV/TSV)
}

// TablePage is one window of a tabular file.
type TablePage struct {
	ReaderID         string     `json:"readerId,omitempty"` // release with CloseTable when leaving this page
	ColumnsTruncated bool       `json:"columnsTruncated,omitempty"`
	Path             string     `json:"path"`
	Sheet            string     `json:"sheet"`
	Columns          []string   `json:"columns"`
	Rows             [][]string `json:"rows"`
	Offset           int        `json:"offset"`
	HasMore          bool       `json:"hasMore"`   // more rows after this window (current filter/sort)
	TotalRows        int        `json:"totalRows"` // -1 when unknown (browse mode); else matched count
	Capped           bool       `json:"capped"`    // the filtered/sorted set hit its row or byte budget
	Delimiter        string     `json:"delimiter"` // delimiter actually used (comma|semicolon|tab|pipe); "" for XLSX
	Message          string     `json:"message"`
}

// tableResult is a cached, fully-realised filtered/sorted result, served paged.
type tableResult struct {
	columnsTruncated bool
	key              string
	sheet            string
	delim            string
	columns          []string
	rows             [][]string
	capped           bool
	capReason        string
}

// QueryTable returns a window of a CSV/TSV/XLSX file for the analytics grid. The
// first row is the header. Browsing reads only the requested window straight off
// disk; a filter or sort is applied across the entire file (the realised result
// is cached so paging through it doesn't rescan).
func (s *Service) QueryTable(ctx context.Context, rel string, q TableQuery) (TablePage, error) {
	if err := ctx.Err(); err != nil {
		return TablePage{}, err
	}
	root, generation := s.workspaceSnapshot()
	abs, err := paths.Resolve(root, rel)
	if err != nil {
		return TablePage{}, err
	}
	limit := q.Limit
	if limit <= 0 || limit > tablePageMax {
		limit = tablePageMax
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	out := TablePage{Path: rel, Offset: q.Offset, TotalRows: -1, Columns: []string{}, Rows: [][]string{}}

	if ext := strings.ToLower(filepath.Ext(rel)); ext == ".xlsx" || ext == ".xlsm" {
		if st, e := os.Stat(abs); e == nil && st.Size() > maxXlsxBytes {
			out.Message = "Workbook is too large to preview."
			if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
				return TablePage{}, err
			}
			return out, nil
		}
	}

	if strings.TrimSpace(q.Filter) == "" && q.SortCol < 0 {
		return s.tableBrowse(ctx, root, generation, abs, rel, q.Delimiter, q.Offset, limit, out)
	}

	// Filtering/sorting is a different access mode — release any browse cursor.
	s.tableMu.Lock()
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		s.tableMu.Unlock()
		return TablePage{}, err
	}
	s.dropBrowseCursor()
	s.tableMu.Unlock()

	res, err := s.tableResultFor(ctx, root, generation, abs, rel, q)
	if err != nil {
		return TablePage{}, err
	}
	out.Sheet = res.sheet
	out.Columns = res.columns
	out.ColumnsTruncated = res.columnsTruncated
	out.Capped = res.capped
	out.Delimiter = res.delim
	total := len(res.rows)
	out.TotalRows = total
	start := q.Offset
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	pageBytes, err := tableRowBytes(out.Columns)
	if err != nil {
		return TablePage{}, err
	}
	if pageBytes > tablePageMaxBytes {
		return TablePage{}, errors.New("table header exceeds the page byte budget")
	}
	for i := start; i < end; i++ {
		rowBytes, err := tableRowBytes(res.rows[i])
		if err != nil {
			return TablePage{}, err
		}
		if pageBytes+rowBytes > tablePageMaxBytes {
			if len(out.Rows) == 0 {
				return TablePage{}, fmt.Errorf("table row %d cannot fit beside the header within the page byte budget", i+1)
			}
			break
		}
		out.Rows = append(out.Rows, res.rows[i])
		pageBytes += rowBytes
	}
	out.HasMore = start+len(out.Rows) < total
	if res.capped {
		out.Message = "Only the first matching rows fit within the " + res.capReason + ". Narrow the filter to inspect omitted rows."
	}
	if total == 0 && !res.capped {
		out.Message = "No rows match the filter."
	}
	if len(out.Columns) == 0 {
		out.Message = "No columns found in the leading rows."
	}
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return TablePage{}, err
	}
	return out, nil
}
