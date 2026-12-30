package replace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// hasMySQLDumpHeader only trusts the initial dump banner, optionally
// preceded by the UTF-8 BOM and MariaDB's exact sandbox directive.
func hasMySQLDumpHeader(reader *bufio.Reader) bool {
	p, _ := reader.Peek(128)
	p = bytes.TrimPrefix(p, []byte("\xef\xbb\xbf"))
	if rest, ok := bytes.CutPrefix(p, []byte("/*M!999999\\- enable the sandbox mode */")); ok {
		p = bytes.TrimLeft(rest, " \t\r\n")
	}
	for _, banner := range []string{"-- MySQL dump ", "-- MariaDB dump "} {
		if rest, ok := bytes.CutPrefix(p, []byte(banner)); ok && len(rest) > 0 && isASCIIDigit(rest[0]) {
			return true
		}
	}
	return false
}

type sqlLiteralPrefix uint8

const (
	sqlLiteralText sqlLiteralPrefix = iota
	sqlLiteralOpaque
	sqlLiteralUnsupported
)

func classifySQLLiteralPrefix(history []byte) sqlLiteralPrefix {
	if trimmed := bytes.TrimRight(history, " \r\n\t\f"); len(trimmed) >= len("_binary") {
		start := len(trimmed) - len("_binary")
		if (start == 0 || !isSQLIdentifierByte(trimmed[start-1])) && bytes.EqualFold(trimmed[start:], []byte("_binary")) {
			return sqlLiteralOpaque
		}
	}
	if len(history) == 0 || isSQLSpace(history[len(history)-1]) {
		return sqlLiteralText
	}
	end := len(history)
	start := end
	for start > 0 && isSQLIdentifierByte(history[start-1]) {
		start--
	}
	if start == end {
		return sqlLiteralText
	}
	token := strings.ToUpper(string(history[start:end]))
	switch token {
	case "X", "B":
		return sqlLiteralOpaque
	case "E":
		return sqlLiteralUnsupported
	case "N":
		return sqlLiteralText
	}
	if strings.HasPrefix(token, "_") {
		return sqlLiteralText
	}
	return sqlLiteralUnsupported
}

func beginsSQLDollarQuote(reader *bufio.Reader) bool {
	const maxTagBytes = 64
	peek, err := reader.Peek(maxTagBytes)
	if err != nil && len(peek) == 0 {
		return false
	}
	for index, b := range peek {
		if b == '$' {
			return index == 0 || isSQLDollarTagStart(peek[0])
		}
		if !isSQLIdentifierByte(b) && b < 128 {
			return false
		}
	}
	// A tag longer than the bounded lookahead cannot be disambiguated.
	return len(peek) == maxTagBytes && isSQLDollarTagStart(peek[0])
}

func isSQLDollarTagStart(b byte) bool {
	return b == '_' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= 128
}

func isSQLIdentifierByte(b byte) bool {
	return b == '_' || b == '$' || b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

func isSQLSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '\f':
		return true
	default:
		return false
	}
}

// readSQLSingleQuotedLiteral is called after the opening quote has already
// been consumed. raw includes both delimiters exactly as read.
func readSQLSingleQuotedLiteral(ctx context.Context, reader *bufio.Reader, mysql bool) (decoded []byte, raw []byte, consumed int64, hasBackslash bool, err error) {
	raw = append(raw, '\'')
	for {
		if len(decoded) > MaxSQLSerializedLiteralBytes {
			return nil, nil, consumed, hasBackslash, fmt.Errorf("%w: SQL string literal exceeds %d decoded bytes", ErrSQLReplaceResourceLimit, MaxSQLSerializedLiteralBytes)
		}
		if len(decoded)%(32*1024) == 0 && ctx.Err() != nil {
			return nil, nil, consumed, hasBackslash, ctx.Err()
		}
		b, readErr := reader.ReadByte()
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil, nil, consumed, hasBackslash, fmt.Errorf("unterminated string: %w", ErrUnsupportedSQLReplaceContext)
			}
			return nil, nil, consumed, hasBackslash, readErr
		}
		consumed++
		raw = append(raw, b)
		if b == '\'' {
			next, peekErr := reader.Peek(1)
			if peekErr == nil && next[0] == '\'' {
				doubled, _ := reader.ReadByte()
				consumed++
				raw = append(raw, doubled)
				decoded = append(decoded, '\'')
				continue
			}
			return decoded, raw, consumed, hasBackslash, nil
		}
		if b == '\\' {
			hasBackslash = true
			escaped, escapeErr := reader.ReadByte()
			if escapeErr != nil {
				if !errors.Is(escapeErr, io.EOF) {
					return nil, nil, consumed, hasBackslash, escapeErr
				}
				return nil, nil, consumed, hasBackslash, fmt.Errorf("incomplete backslash escape: %w", ErrUnsupportedSQLReplaceContext)
			}
			consumed++
			if escaped == '\'' && !mysql {
				return nil, nil, consumed, hasBackslash, fmt.Errorf("ambiguous backslash before quote: %w", ErrUnsupportedSQLReplaceContext)
			}
			if mysql && !bytes.ContainsRune([]byte("0bnrtZ\\'\""), rune(escaped)) {
				return nil, nil, consumed, hasBackslash, fmt.Errorf("unsupported MySQL escape: %w", ErrUnsupportedSQLReplaceContext)
			}
			raw = append(raw, escaped)
			decoded = append(decoded, decodeSQLBackslashEscape(escaped))
		} else {
			decoded = append(decoded, b)
		}
	}
}

func decodeSQLBackslashEscape(b byte) byte {
	switch b {
	case '0':
		return 0
	case 'b':
		return '\b'
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case 'Z':
		return 26
	default:
		return b
	}
}

func startsNoBackslashMode(b byte, reader *bufio.Reader) bool {
	if b != 'N' && b != 'n' {
		return false
	}
	const tail = "O_BACKSLASH_ESCAPES"
	next, _ := reader.Peek(len(tail))
	return bytes.EqualFold(next, []byte(tail))
}

// Without a dump banner, either MySQL escapes or literal backslashes can
// be in effect. Both interpretations collapse doubled single quotes.
func ambiguousLiteralMatch(raw, decoded, find []byte, opts BatchOptions) bool {
	if hasSQLPlainMatch(decoded, find, opts) {
		return true
	}
	standard := raw[1 : len(raw)-1]
	if bytes.Contains(standard, []byte("''")) {
		standard = bytes.ReplaceAll(standard, []byte("''"), []byte("'"))
	}
	return hasSQLPlainMatch(standard, find, opts)
}

func appendSQLSingleQuotedLiteral(dst []byte, value []byte, mysql bool) ([]byte, error) {
	if len(value) > MaxSQLSerializedOutputLiteralBytes {
		return nil, fmt.Errorf("%w: rewritten SQL literal exceeds %d bytes", ErrSQLReplaceResourceLimit, MaxSQLSerializedOutputLiteralBytes)
	}
	dst = append(dst, '\'')
	for _, b := range value {
		if mysql {
			// Re-encode the MySQL escapes after recomputing any embedded
			// serialized lengths in decoded bytes.
			if i := strings.IndexByte("\x00\b\n\r\t\x1a\\\"", b); i >= 0 {
				dst = append(dst, '\\', "0bnrtZ\\\""[i])
				continue
			}
		}
		switch b {
		case '\'':
			dst = append(dst, '\'', '\'')
		case '\\', 0, 26:
			return nil, ErrUnsupportedSQLReplaceContext
		default:
			dst = append(dst, b)
		}
	}
	dst = append(dst, '\'')
	return dst, nil
}

// Inspect only code emitted by the lexer. A token can straddle any read
// boundary, and comments between DDL keywords count as whitespace.
type sqlReplaceContextDetector struct {
	token    [32]byte
	n        int
	previous string
	first    string
	create   bool
}

func (d *sqlReplaceContextDetector) Inspect(chunk []byte) bool {
	for _, c := range chunk {
		if isSQLIdentifierByte(c) {
			if d.n < len(d.token) {
				if c >= 'a' && c <= 'z' {
					c -= 'a' - 'A'
				}
				d.token[d.n] = c
				d.n++
			}
			continue
		}
		if d.n > 0 {
			word := string(d.token[:d.n])
			d.n = 0
			if d.first == "" {
				d.first = word
			}
			switch word {
			case "DELIMITER", "NO_BACKSLASH_ESCAPES", "COPY":
				return true
			case "GO":
				if c == '\r' || c == '\n' {
					return true
				}
			case "TERM":
				if d.previous == "SET" {
					return true
				}
			case "CREATE":
				d.create = true
			case "OR", "REPLACE", "TEMP", "TEMPORARY", "IF", "NOT", "EXISTS":
			case "DEFINER", "TRIGGER", "PROCEDURE", "FUNCTION", "EVENT":
				if d.create {
					return true
				}
			default:
				d.create = false
			}
			d.previous = word
		}
		if c == ';' {
			*d = sqlReplaceContextDetector{}
		}
	}
	return false
}

func (d *sqlReplaceContextDetector) dataStatement() bool {
	return d.first == "INSERT" || d.first == "REPLACE"
}
