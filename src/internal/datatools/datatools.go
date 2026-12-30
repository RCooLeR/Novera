// Package datatools provides pure-Go inspection utilities for tabular data and
// SQL dumps — CSV column-schema inference and SQL-dump table analysis — adapted
// from code historically labeled Quarry (the exact upstream is unresolved).
// Everything streams or works off a bounded
// sample, so the functions stay memory-safe on multi-GB inputs.
package datatools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"novera/internal/bigfile/plugins/csv"
)

// --- CSV schema inference ---

// SchemaColumn describes one inferred column.
type SchemaColumn struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"` // BIGINT | DOUBLE | BOOLEAN | TEXT
	NonNull int      `json:"nonNull"`
	Null    int      `json:"null"`
	Samples []string `json:"samples"` // up to 3 example values
}

// SchemaResult is the inferred schema of a CSV/TSV file.
type SchemaResult struct {
	Columns     []SchemaColumn `json:"columns"`
	RowsScanned int            `json:"rowsScanned"`
	Truncated   bool           `json:"truncated"` // stopped at the row cap
}

type kind int

const (
	kEmpty kind = iota
	kInt
	kFloat
	kBool
	kText
)

// classifyValue returns the value's kind (int/float/bool/text).
func classifyValue(v string) kind {
	t := strings.TrimSpace(v)
	if t == "" {
		return kEmpty
	}
	if t != v || strings.HasPrefix(t, "+") {
		return kText
	}
	digits := strings.TrimPrefix(t, "-")
	if len(digits) > 1 && digits[0] == '0' && digits[1] != '.' {
		return kText
	}
	if _, err := strconv.ParseInt(t, 10, 64); err == nil {
		return kInt
	}
	if !strings.ContainsAny(t, ".eE") && len(digits) > 0 && digits[0] >= '0' && digits[0] <= '9' {
		return kText
	}
	if f, err := strconv.ParseFloat(t, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
		return kFloat
	}
	switch strings.ToLower(t) {
	case "true", "false":
		return kBool
	}
	return kText
}

// promote widens two kinds: int+float→float; any disagreement→text.
func promote(a, b kind) kind {
	if a == kEmpty {
		return b
	}
	if b == kEmpty || a == b {
		return a
	}
	if (a == kInt && b == kFloat) || (a == kFloat && b == kInt) {
		return kFloat
	}
	return kText
}

func sqlType(k kind) string {
	switch k {
	case kInt:
		return "BIGINT"
	case kFloat:
		return "DOUBLE"
	case kBool:
		return "BOOLEAN"
	default:
		return "TEXT"
	}
}

func clipRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// InferCSVSchema reads up to maxRows data rows (after a header row) and infers a
// SQL-ish type per column, with null counts and a few sample values.
func InferCSVSchema(r io.Reader, comma rune, maxRows int) (SchemaResult, error) {
	if maxRows <= 0 {
		maxRows = 200
	}
	cr, err := csv.NewTableReader(r, comma)
	if err != nil {
		return SchemaResult{}, err
	}
	header, err := cr.Read()
	if err == io.EOF {
		return SchemaResult{Columns: []SchemaColumn{}}, nil
	}
	if err != nil {
		return SchemaResult{}, err
	}
	n := len(header)
	kinds := make([]kind, n)
	nonNull := make([]int, n)
	nulls := make([]int, n)
	samples := make([][]string, n)

	scanned := 0
	truncated := false
	for {
		rec, e := cr.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return SchemaResult{}, fmt.Errorf("read CSV data record %d: %w", scanned+1, e)
		}
		if scanned >= maxRows {
			truncated = true
			break
		}
		for i := 0; i < n; i++ {
			v := rec[i]
			if strings.TrimSpace(v) == "" {
				nulls[i]++
				continue
			}
			nonNull[i]++
			kinds[i] = promote(kinds[i], classifyValue(v))
			if len(samples[i]) < 3 {
				samples[i] = append(samples[i], clipRunes(v, 48))
			}
		}
		scanned++
	}

	cols := make([]SchemaColumn, n)
	for i := 0; i < n; i++ {
		name := strings.TrimSpace(header[i])
		if name == "" {
			name = fmt.Sprintf("col%d", i+1)
		}
		if samples[i] == nil {
			samples[i] = []string{}
		}
		cols[i] = SchemaColumn{Name: name, Type: sqlType(kinds[i]), NonNull: nonNull[i], Null: nulls[i], Samples: samples[i]}
	}
	return SchemaResult{Columns: cols, RowsScanned: scanned, Truncated: truncated}, nil
}

// --- SQL dump analysis ---

// DumpTable is a table discovered in a SQL dump.
type DumpTable struct {
	Name         string `json:"name"`
	CreateOffset int64  `json:"createOffset"` // byte offset of CREATE TABLE, or -1
	InsertOffset int64  `json:"insertOffset"` // byte offset of first INSERT INTO, or -1
}

// DumpSummary inventories a SQL dump.
type DumpSummary struct {
	Tables       []DumpTable `json:"tables"`
	CreateTables int         `json:"createTables"` // count of CREATE TABLE statements
	InsertTables int         `json:"insertTables"` // count of INSERT INTO statements
	CopyBlocks   int         `json:"copyBlocks"`   // count of COPY … FROM stdin blocks (pg_dump)
	Mysqldump    bool        `json:"mysqldump"`
	Truncated    bool        `json:"truncated"` // stopped at the byte cap
}

// AnalyzeSQLDump inventories the supported statements in a SQL dump. A
// positive maxBytes bounds the scan to complete statements within that cap.
func AnalyzeSQLDump(r io.Reader, maxBytes int64) (DumpSummary, error) {
	return AnalyzeSQLDumpContext(context.Background(), r, maxBytes)
}

// AnalyzeSQLDumpContext is the cancellable form used by tracked workspace jobs.
// It retains only a bounded statement prefix while draining arbitrarily large
// extended-INSERT lines.
func AnalyzeSQLDumpContext(ctx context.Context, r io.Reader, maxBytes int64) (DumpSummary, error) {
	return scanDump(ctx, r, maxBytes, nil)
}

func scanDump(ctx context.Context, r io.Reader, maxBytes int64, visit func(string, int64, int64, string) error) (DumpSummary, error) {
	if maxBytes > 0 && maxBytes < math.MaxInt64 {
		r = io.LimitReader(r, maxBytes+1)
	}
	d := newDumpScanner(ctx, r, true)
	var sum DumpSummary
	idx := map[string]int{}
	if err := checkContext(ctx); err != nil {
		return sum, err
	}
	sample, _ := d.br.Peek(4096)
	sum.Mysqldump = strings.Contains(strings.ToLower(string(sample)), "mysqldump")
	for {
		stmt, err := d.next()
		if maxBytes > 0 && d.offset > maxBytes {
			sum.Truncated = true
			return sum, nil
		}
		if err == io.EOF {
			return sum, nil
		}
		if err != nil {
			return sum, err
		}
		switch stmt.kind {
		case "create":
			sum.CreateTables++
		case "insert":
			sum.InsertTables++
		case "copy":
			sum.CopyBlocks++
			err = d.copyRows(stmt.table, nil)
			if maxBytes > 0 && d.offset > maxBytes {
				sum.Truncated = true
				return sum, nil
			}
			if err != nil {
				return sum, err
			}
		case "alter", "index":
			// Preserve schema changes in source order without counting rows.
		default:
			continue
		}
		if _, ok := idx[stmt.table]; !ok && len(idx) >= 10000 {
			return sum, errors.New("dump exceeds the 10,000 table analysis limit")
		}
		recordTable(&sum, idx, stmt.table, stmt.start, stmt.kind)
		if visit != nil {
			if err := visit(stmt.table, stmt.start, d.offset, d.restriction); err != nil {
				return sum, err
			}
		}
	}
}

func recordTable(sum *DumpSummary, idx map[string]int, name string, off int64, kind string) {
	i, ok := idx[name]
	if !ok {
		i = len(sum.Tables)
		idx[name] = i
		sum.Tables = append(sum.Tables, DumpTable{Name: name, CreateOffset: -1, InsertOffset: -1})
	}
	if kind == "create" {
		if sum.Tables[i].CreateOffset < 0 {
			sum.Tables[i].CreateOffset = off
		}
	} else if (kind == "insert" || kind == "copy") && sum.Tables[i].InsertOffset < 0 {
		sum.Tables[i].InsertOffset = off
	}
}
