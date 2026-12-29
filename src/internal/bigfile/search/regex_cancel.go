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
	return func(data []byte) []int {
		reader.data.Reset(data)
		return re.FindReaderIndex(reader)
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
