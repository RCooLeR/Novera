package reshape

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"novera/internal/bigfile/plugins/sql/analyze"
)

// SampleValuesStatement validates a single analyzed INSERT or REPLACE without retaining
// all its tuples. The caller lends the bounded prefix as the result buffer.
// Validate the remainder too, including clauses that can change row meaning.
func SampleValuesStatement(ctx context.Context, prefix []byte, tail io.Reader, total int64, maxRows int, mode analyze.StringMode) ([]byte, int, error) {
	if len(prefix) == 0 || int64(len(prefix)) > total || tail == nil || maxRows <= 0 {
		return nil, 0, errors.New("invalid streamed VALUES sample")
	}
	if err := ctxErr(ctx); err != nil {
		return nil, 0, err
	}
	start := skipLeadingTrivia(prefix)
	values := findValues(prefix[start:], mode)
	if values < 0 && int64(len(prefix)) < total {
		return nil, 0, sampleLimit(len(prefix))
	}
	if values < 0 || (!matchKeyword(prefix, start, "insert") && !matchKeyword(prefix, start, "replace")) ||
		containsTopLevelKeyword(prefix[start:start+values], "overwrite", mode) || containsTopLevelKeyword(prefix[start:start+values], "select", mode) {
		return nil, 0, fmt.Errorf("%w: expected INSERT or REPLACE with a VALUES list", ErrUnsupportedInsert)
	}
	scan := tupleSample{
		guard: reshapeSafetyGuard{strings: mode}, lex: lexer{strings: mode},
		values: int64(start + values), maxRows: maxRows, limit: int64(len(prefix)),
	}
	if err := scan.read(ctx, io.MultiReader(bytes.NewReader(prefix), tail), total); err != nil {
		return nil, 0, err
	}
	prefix[scan.end] = ';'
	return prefix[:scan.end+1], scan.rows, nil
}

func sampleLimit(limit int) error {
	return fmt.Errorf("requested VALUES sample exceeds the %d-byte memory limit. Request fewer rows or use smaller source batches", limit)
}

type tupleSample struct {
	guard              reshapeSafetyGuard
	lex                lexer
	values, limit, end int64
	maxRows, rows      int
	depth              int64
	afterTuple, done   bool
	previous           byte
}

func (s *tupleSample) read(ctx context.Context, source io.Reader, total int64) error {
	// Keep enough right context for every statementDependent keyword and
	// executable comment marker even when one crosses a buffer boundary.
	const lookahead = 32
	r := bufio.NewReaderSize(source, int(min(total, 64<<10)))
	for offset := int64(0); offset < total; {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		window, err := r.Peek(int(min(total-offset, int64(r.Size()))))
		if err != nil {
			if errors.Is(err, io.EOF) {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		count := len(window)
		if total-offset > int64(count) {
			count -= lookahead
		}
		for i, c := range window[:count] {
			if err := s.step(window, i, offset+int64(i)); err != nil {
				return err
			}
			s.previous = c
		}
		if _, err := r.Discard(count); err != nil {
			return err
		}
		offset += int64(count)
	}
	if err := s.guard.Finish(); err != nil {
		return err
	}
	if !s.done || s.lex.inLiteral() {
		return ErrIncompleteStatement
	}
	return ctxErr(ctx)
}

func (s *tupleSample) step(window []byte, i int, offset int64) error {
	c := window[i]
	if err := s.guard.Step(c); err != nil {
		return err
	}
	if !s.lex.inLiteral() && executableCommentStart(window[i:]) {
		return fmt.Errorf("%w: executable or optimizer comment in sampled values", ErrUnsupportedInsert)
	}
	live := s.lex.step(c)
	if offset < s.values {
		if live && c == ';' {
			return ErrUnsupportedInsert
		}
		return nil
	}
	if s.depth == 0 {
		if isSpace(c) {
			return nil
		}
		if !s.done && s.afterTuple && (c == ',' || c == ';') {
			s.done = c == ';'
			s.afterTuple = false
			return nil
		}
		if s.done || s.afterTuple || c != '(' {
			return fmt.Errorf("%w: expected VALUES tuple or separator at byte %d", ErrUnsupportedInsert, offset)
		}
	}
	if s.rows < s.maxRows && offset >= s.limit-1 {
		return sampleLimit(int(s.limit))
	}
	if !live {
		return nil
	}
	if (c == '@' || !isWordByte(s.previous)) && statementDependent(window, i) {
		return fmt.Errorf("%w: statement-dependent tuple at byte %d", ErrUnsupportedInsert, offset)
	}
	switch c {
	case '(':
		s.depth++
	case ')':
		s.depth--
		if s.depth == 0 {
			s.afterTuple = true
			if s.rows < s.maxRows {
				s.rows++
				s.end = offset + 1
			}
		}
	case ';':
		return ErrIncompleteStatement
	}
	return nil
}
