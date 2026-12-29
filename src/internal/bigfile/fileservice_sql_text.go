package bigfile

import (
	"bytes"
	"errors"
	"io"

	"golang.org/x/text/encoding"
	"golang.org/x/text/transform"
)

// Keep validating after the encoding probe. A bare CR can terminate a line
// comment in the lexer but not in a MySQL client, changing statement ownership.
func sqlTextReader(r io.Reader) io.Reader {
	return &sqlLineReader{reader: transform.NewReader(r, encoding.UTF8Validator)}
}

type sqlLineReader struct {
	reader  io.Reader
	priorCR bool
}

func (r *sqlLineReader) Read(buf []byte) (int, error) {
	n, err := r.reader.Read(buf)
	b := buf[:n]
	if bytes.IndexByte(b, 0) >= 0 {
		return 0, errors.New("NUL byte in SQL text")
	}
	for len(b) > 0 {
		if r.priorCR && b[0] != '\n' {
			return 0, errors.New("bare carriage return in SQL text")
		}
		r.priorCR = false
		i := bytes.IndexByte(b, '\r')
		if i < 0 {
			break
		}
		b = b[i+1:]
		r.priorCR = true
	}
	if r.priorCR && err == io.EOF {
		return 0, errors.New("bare carriage return at end of SQL dump")
	}
	return n, err
}
