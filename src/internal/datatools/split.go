package datatools

import (
	"context"
	"errors"
	"io"
)

type dumpRange struct{ start, end int64 }

// DumpSplit holds only offsets in the original file, including COPY payloads.
type DumpSplit struct {
	Tables []DumpTable
	ranges map[string][]dumpRange
}

func PlanDumpSplit(ctx context.Context, source io.Reader) (DumpSplit, error) {
	plan := DumpSplit{ranges: make(map[string][]dumpRange)}
	count := 0
	summary, err := scanDump(ctx, source, 0, func(table string, start, end int64) error {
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
	var total int64
	buf := make([]byte, 64<<10)
	for _, region := range ranges {
		for pos := region.start; pos < region.end; {
			if err := ctx.Err(); err != nil {
				return total, err
			}
			chunk := buf[:min(int64(len(buf)), region.end-pos)]
			if _, err := source.ReadAt(chunk, pos); err != nil {
				return total, err
			}
			if err := writeAll(dst, chunk); err != nil {
				return total, err
			}
			pos += int64(len(chunk))
			total += int64(len(chunk))
		}
		if err := writeAll(dst, []byte{'\n'}); err != nil {
			return total, err
		}
		total++
	}
	return total, nil
}
