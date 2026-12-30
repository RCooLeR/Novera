package datatools

import (
	"context"
	"errors"
	"io"
)

type dumpRange struct{ start, end int64 }

// DumpSplit retains source offsets and the optional pg_dump guard key.
type DumpSplit struct {
	Tables      []DumpTable
	ranges      map[string][]dumpRange
	restriction string
}

func PlanDumpSplit(ctx context.Context, source io.Reader) (DumpSplit, error) {
	plan := DumpSplit{ranges: make(map[string][]dumpRange)}
	count := 0
	summary, err := scanDump(ctx, source, 0, func(table string, start, end int64, restriction string) error {
		plan.restriction = restriction
		if count >= 1_000_000 {
			return errors.New("split exceeds the 1,000,000 statement limit")
		}
		count++
		plan.ranges[table] = append(plan.ranges[table], dumpRange{start, end})
		return nil
	})
	if err != nil {
		return DumpSplit{}, err
	}
	plan.Tables = summary.Tables
	return plan, nil
}

func (p DumpSplit) WriteTable(ctx context.Context, source io.ReaderAt, table string, dst io.Writer) (int64, error) {
	ranges := p.ranges[table]
	if len(ranges) == 0 {
		return 0, errors.New("table missing from split plan")
	}
	if err := checkContext(ctx); err != nil {
		return 0, err
	}
	cw := &countWriter{w: dst}
	if err := writeRestriction(cw, "restrict", p.restriction); err != nil {
		return cw.n, err
	}
	buf := make([]byte, 64<<10)
	for _, region := range ranges {
		var last byte
		for pos := region.start; pos < region.end; {
			if err := checkContext(ctx); err != nil {
				return cw.n, err
			}
			chunk := buf[:min(int64(len(buf)), region.end-pos)]
			if _, err := source.ReadAt(chunk, pos); err != nil {
				return cw.n, err
			}
			if err := writeAll(cw, chunk); err != nil {
				return cw.n, err
			}
			pos += int64(len(chunk))
			last = chunk[len(chunk)-1]
		}
		if last != '\n' {
			if err := writeAll(cw, []byte{'\n'}); err != nil {
				return cw.n, err
			}
		}
	}
	err := writeRestriction(cw, "unrestrict", p.restriction)
	return cw.n, err
}
