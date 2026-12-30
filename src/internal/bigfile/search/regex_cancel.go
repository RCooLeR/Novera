package search

import (
	"bytes"
	"context"
	"io"
	"regexp"
)

// Short, narrow expressions use Go's optimized slice matcher. A long
// alternation or a large counted repeat can spend seconds on one window.
// Give those expressions a cancellable rune stream with the same byte offsets.
func regexpMatcher(ctx context.Context, re *regexp.Regexp, width int) func([]byte) []int {
	if ctx.Done() == nil || (width < 128 && len(re.String()) < 128) {
		return re.FindIndex
	}
	reader := &regexpReader{ctx: ctx}
	// FindReaderIndex cannot use the slice matcher's prefix acceleration.
	// Skip known misses before starting the cancellable rune stream.
	prefix, _ := re.LiteralPrefix()
	literal := []byte(prefix)
	return func(data []byte) []int {
		start := bytes.Index(data, literal)
		if start < 0 || ctx.Err() != nil {
			return nil
		}
		reader.data.Reset(data[start:])
		loc := re.FindReaderIndex(reader)
		if loc != nil {
			loc[0] += start
			loc[1] += start
		}
		return loc
	}
}

type regexpReader struct {
	ctx  context.Context
	data bytes.Reader
}

func (r *regexpReader) ReadRune() (rune, int, error) {
	if r.ctx.Err() != nil {
		return 0, 0, io.EOF
	}
	return r.data.ReadRune()
}
