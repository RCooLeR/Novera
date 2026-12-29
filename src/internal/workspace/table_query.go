package workspace

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// tableResultFor returns the whole-file filtered/sorted result for q, from cache
// when the file (mtime+size) and query are unchanged, else by streaming the file.
func (s *Service) tableResultFor(ctx context.Context, root string, generation uint64, abs, rel string, q TableQuery) (*tableResult, error) {
	key := fmt.Sprintf("%d|%s|%s|%s|%d|%d|%s", generation, abs, fileSig(abs), q.Filter, q.SortCol, q.SortDir, q.Delimiter)

	s.tableMu.Lock()
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		s.tableMu.Unlock()
		return nil, err
	}
	if s.tableCache != nil && s.tableCache.key == key {
		res := s.tableCache
		s.tableMu.Unlock()
		return res, nil
	}
	s.tableMu.Unlock()

	header, it, err := openTableIter(abs, rel, q.Delimiter)
	if err != nil {
		return nil, err
	}
	defer it.close()
	cols := clampCols(header)
	ncols := len(cols)
	headerBytes, err := tableRowBytes(cols)
	if err != nil {
		return nil, err
	}
	filter := strings.ToLower(strings.TrimSpace(q.Filter))
	rows := [][]string{}
	capped := false
	capReason := ""
	columnsTruncated := len(header) > len(cols)
	retainedBytes := headerBytes
	for {
		if err := s.checkTableScan(ctx, root, generation); err != nil {
			return nil, err
		}
		rec, ok, e := it.next()
		if e != nil {
			return nil, e
		}
		if !ok {
			break
		}
		if err := validateTableCells(rec, ncols); err != nil {
			return nil, err
		}
		columnsTruncated = columnsTruncated || len(rec) > ncols
		if filter != "" && !rowMatches(rec, ncols, filter) {
			continue
		}
		row := normalizeRow(rec, ncols)
		rowBytes, err := tableRowBytes(row)
		if err != nil {
			return nil, err
		}
		if retainedBytes+rowBytes > tableResultMaxBytes {
			capped = true
			capReason = "retained-byte budget"
			break
		}
		rows = append(rows, row)
		retainedBytes += rowBytes
		if len(rows) >= tableResultCap {
			capped = true
			capReason = "row-count budget"
			break
		}
	}
	if q.SortCol >= 0 && q.SortCol < ncols {
		dir := q.SortDir
		if dir == 0 {
			dir = 1
		}
		col := q.SortCol
		sort.SliceStable(rows, func(i, j int) bool { return compareCells(rows[i][col], rows[j][col])*dir < 0 })
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res := &tableResult{key: key, sheet: it.sheet, delim: it.delim, columns: cols, rows: rows, capped: capped, capReason: capReason, columnsTruncated: columnsTruncated}
	if err := s.installTableResult(root, generation, res); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) installTableResult(root string, generation uint64, res *tableResult) error {
	s.tableMu.Lock()
	defer s.tableMu.Unlock()
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return err
	}
	s.tableCache = res
	return nil
}

func rowMatches(rec []string, ncols int, lowerFilter string) bool {
	for i := 0; i < ncols && i < len(rec); i++ {
		if strings.Contains(strings.ToLower(rec[i]), lowerFilter) {
			return true
		}
	}
	return false
}

var tableNumRe = regexp.MustCompile(`^-?(0|[1-9]\d*)(\.\d+)?$`)

// Sort text (including codes with leading zeroes) as a separate group so
// mixed comparisons are transitive. Avoid rounding long numbers to float64.
func compareCells(a, b string) int {
	an, bn := strings.TrimSpace(a), strings.TrimSpace(b)
	aok, bok := tableNumRe.MatchString(an), tableNumRe.MatchString(bn)
	if !aok && !bok {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	}
	if !aok {
		return -1
	}
	if !bok {
		return 1
	}
	an, aNeg := strings.CutPrefix(an, "-")
	bn, bNeg := strings.CutPrefix(bn, "-")
	ai, af, _ := strings.Cut(an, ".")
	bi, bf, _ := strings.Cut(bn, ".")
	af, bf = strings.TrimRight(af, "0"), strings.TrimRight(bf, "0")
	aNeg = aNeg && (ai != "0" || af != "")
	bNeg = bNeg && (bi != "0" || bf != "")
	if aNeg != bNeg {
		if aNeg {
			return -1
		}
		return 1
	}
	dir := 1
	if aNeg {
		dir = -1
	}
	if len(ai) < len(bi) {
		return -dir
	}
	if len(ai) > len(bi) {
		return dir
	}
	if cmp := strings.Compare(ai, bi); cmp != 0 {
		return dir * cmp
	}
	return dir * strings.Compare(af, bf)
}
