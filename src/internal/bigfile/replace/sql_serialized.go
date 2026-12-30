package replace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/transform"
)

const (
	// SQL replacement is intentionally bounded per decoded literal. The whole
	// dump remains streaming, but one SQL value must be retained long enough to
	// validate and, when necessary, rebuild its PHP serialization structure.
	MaxSQLSerializedLiteralBytes       = 32 * 1024 * 1024
	MaxSQLSerializedOutputLiteralBytes = 64 * 1024 * 1024
	MaxSQLReplacePatternBytes          = 1024 * 1024
	MaxSQLReplaceReplacementBytes      = 16 * 1024 * 1024

	maxPHPSerializedDepth = 128
	maxPHPSerializedNodes = 1_000_000
	maxSQLLexerNesting    = 64
)

var (
	ErrUnsupportedPHPSerializedData = errors.New("replacement stopped: unsupported or malformed PHP/WordPress serialized data; no output was published")
	ErrUnsupportedSQLReplaceContext = errors.New("replacement stopped: unsupported SQL dump context detected; comments and identifiers are preserved, while routines, custom delimiters, opaque literals, and ambiguous escape modes are not rewritten; no output was published")
	ErrSQLReplaceResourceLimit      = errors.New("SQL replacement resource limit exceeded")
)

type sqlLexState uint8

const (
	sqlLexNormal sqlLexState = iota
	sqlLexLineComment
	sqlLexBlockComment
	sqlLexBacktickIdentifier
	sqlLexDoubleQuotedIdentifier
	sqlLexBracketIdentifier
)

// ReplaceSQLPlain streams a SQL dump from src to dst and applies plain
// replacement only to decoded single-quoted SQL values. It preserves the exact
// source spelling of every untouched literal, comment, and identifier.
//
// Native PHP/WordPress serialized values are parsed structurally and their
// byte lengths are recalculated. Ambiguous SQL dialect constructs fail closed;
// callers must publish dst atomically only after this function succeeds.
func ReplaceSQLPlain(ctx context.Context, src io.Reader, dst io.Writer, total int64, find []byte, replacement []byte, opts BatchOptions) (int64, error) {
	summary, err := ReplaceSQLPlainWithReport(ctx, src, dst, total, find, replacement, opts)
	return summary.Matches, err
}

// SQLReplaceReport counts regions, not matches, outside the supported scope.
// No part of the original text is retained for reporting.
type SQLReplaceReport struct {
	Matches                    int64
	TextLiterals               int64
	QuotedRegions              int64
	BinaryLiterals             int64
	Comments                   int64
	ExecutableComments         int64
	MatchingExecutableComments int64
}

// ReplaceSQLPlainWithReport runs ReplaceSQLPlain and reports its coverage.
func ReplaceSQLPlainWithReport(ctx context.Context, src io.Reader, dst io.Writer, total int64, find, replacement []byte, opts BatchOptions) (SQLReplaceReport, error) {
	var report SQLReplaceReport
	var err error
	report.Matches, err = replaceSQLPlain(ctx, src, dst, total, find, replacement, opts, &report)
	return report, err
}

func replaceSQLPlain(ctx context.Context, src io.Reader, dst io.Writer, total int64, find, replacement []byte, opts BatchOptions, report *SQLReplaceReport) (int64, error) {
	if src == nil || dst == nil {
		return 0, errors.New("SQL replacement source and destination are required")
	}
	if len(find) == 0 {
		return 0, errors.New("empty pattern")
	}
	if len(find) > MaxSQLReplacePatternBytes {
		return 0, fmt.Errorf("%w: pattern has %d bytes, maximum is %d", ErrSQLReplaceResourceLimit, len(find), MaxSQLReplacePatternBytes)
	}
	if len(replacement) > MaxSQLReplaceReplacementBytes {
		return 0, fmt.Errorf("%w: replacement has %d bytes, maximum is %d", ErrSQLReplaceResourceLimit, len(replacement), MaxSQLReplaceReplacementBytes)
	}
	if !utf8.Valid(find) || !utf8.Valid(replacement) {
		return 0, fmt.Errorf("%w: find and replacement text must be UTF-8", ErrUnsupportedSQLReplaceContext)
	}
	// Without an explicit dialect, emitting backslash/control escapes is
	// ambiguous between MySQL and standard-conforming SQL. Quotes are safe
	// because the output always uses the portable doubled-quote spelling.
	if bytes.IndexByte(replacement, '\\') >= 0 ||
		bytes.IndexByte(replacement, 0) >= 0 ||
		bytes.IndexByte(replacement, 26) >= 0 {
		return 0, fmt.Errorf("%w: replacement contains dialect-dependent escape bytes", ErrUnsupportedSQLReplaceContext)
	}
	if total < 0 {
		return 0, errors.New("negative SQL source size")
	}
	if opts.ChunkSize < 0 || opts.ChunkSize > 64*1024*1024 {
		return 0, fmt.Errorf("%w: invalid reader buffer size %d", ErrSQLReplaceResourceLimit, opts.ChunkSize)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	readerSize := opts.ChunkSize
	if readerSize == 0 {
		readerSize = 64 * 1024
	}
	if readerSize < 4*1024 {
		readerSize = 4 * 1024
	}
	// Metadata samples only the beginning of the dump. Validate the full
	// stream before its staged output can be published.
	reader := bufio.NewReaderSize(transform.NewReader(src, encoding.UTF8Validator), readerSize)
	mysql := hasMySQLDumpHeader(reader)
	writer := bufio.NewWriterSize(dst, plainReplaceWriteBufferSize)
	detector := sqlReplaceContextDetector{}
	code := make([]byte, 0, 64*1024)
	history := make([]byte, 0, 128)
	state := sqlLexNormal
	blockDepth := 0
	executable := false
	var executableBody []byte
	var binary sqlBinaryToken
	var processed int64
	var regionStart int64
	var matches int64
	var nextProgress int64 = 4 * 1024 * 1024

	appendHistory := func(p []byte) {
		const maxHistory = 128
		if len(p) >= maxHistory {
			history = append(history[:0], p[len(p)-maxHistory:]...)
			return
		}
		if len(history)+len(p) > maxHistory {
			drop := len(history) + len(p) - maxHistory
			copy(history, history[drop:])
			history = history[:len(history)-drop]
		}
		history = append(history, p...)
	}
	flushCode := func() error {
		if len(code) == 0 {
			return nil
		}
		if detector.Inspect(code) {
			return fmt.Errorf("unsupported SQL mode or statement near byte %d: %w", processed, ErrUnsupportedSQLReplaceContext)
		}
		code = code[:0]
		return nil
	}
	appendCode := func(p ...byte) error {
		code = append(code, p...)
		appendHistory(p)
		if len(code) >= 64*1024 {
			return flushCode()
		}
		return nil
	}
	writeByte := func(b byte) error {
		return writer.WriteByte(b)
	}
	reportProgress := func(force bool) {
		if opts.Progress == nil {
			return
		}
		if force || processed >= nextProgress {
			opts.Progress(Progress{BytesProcessed: processed, BytesTotal: total, Matches: matches})
			for nextProgress <= processed {
				nextProgress += 4 * 1024 * 1024
			}
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return matches, err
		}
		b, readErr := reader.ReadByte()
		if readErr != nil {
			if errors.Is(readErr, encoding.ErrInvalidUTF8) {
				return matches, fmt.Errorf("invalid UTF-8 at byte %d: %w", processed, readErr)
			}
			if !errors.Is(readErr, io.EOF) {
				return matches, readErr
			}
			switch state {
			case sqlLexBlockComment:
				return matches, fmt.Errorf("unterminated block comment at byte %d: %w", regionStart, ErrUnsupportedSQLReplaceContext)
			case sqlLexBacktickIdentifier, sqlLexDoubleQuotedIdentifier, sqlLexBracketIdentifier:
				return matches, fmt.Errorf("unterminated quoted region at byte %d: %w", regionStart, ErrUnsupportedSQLReplaceContext)
			}
			if err := flushCode(); err != nil {
				return matches, err
			}
			if binary.finish() {
				report.BinaryLiterals++
			}
			if total != processed {
				return matches, fmt.Errorf("SQL source size changed while reading: processed %d of %d bytes", processed, total)
			}
			reportProgress(true)
			if err := writer.Flush(); err != nil {
				return matches, err
			}
			return matches, nil
		}
		processed++
		if state == sqlLexNormal && binary.step(b) {
			report.BinaryLiterals++
		}

		switch state {
		case sqlLexLineComment:
			if err := writeByte(b); err != nil {
				return matches, err
			}
			if b == '\n' || b == '\r' {
				state = sqlLexNormal
				if err := appendCode('\n'); err != nil {
					return matches, err
				}
			}

		case sqlLexBlockComment:
			// Versioned comments can change SQL_MODE. Include their contents
			// in the bounded directive scan before accepting another literal.
			if executable {
				if len(executableBody) >= MaxSQLSerializedLiteralBytes {
					return matches, fmt.Errorf("executable SQL comment at byte %d exceeds %d bytes: %w", regionStart, MaxSQLSerializedLiteralBytes, ErrSQLReplaceResourceLimit)
				}
				executableBody = append(executableBody, b)
				if err := appendCode(b); err != nil {
					return matches, err
				}
			}
			if err := writeByte(b); err != nil {
				return matches, err
			}
			if b == '/' {
				if next, peekErr := reader.Peek(1); peekErr == nil && next[0] == '*' {
					if executable {
						return matches, fmt.Errorf("nested executable SQL comment at byte %d: %w", regionStart, ErrUnsupportedSQLReplaceContext)
					}
					nested, _ := reader.ReadByte()
					processed++
					if err := writeByte(nested); err != nil {
						return matches, err
					}
					blockDepth++
					if blockDepth > maxSQLLexerNesting {
						return matches, fmt.Errorf("comment nesting exceeds %d levels at byte %d: %w", maxSQLLexerNesting, processed-2, ErrUnsupportedSQLReplaceContext)
					}
				}
			} else if b == '*' {
				if next, peekErr := reader.Peek(1); peekErr == nil && next[0] == '/' {
					end, _ := reader.ReadByte()
					processed++
					if err := writeByte(end); err != nil {
						return matches, err
					}
					blockDepth--
					if blockDepth == 0 {
						if executable && hasSQLPlainMatch(executableBody[:len(executableBody)-1], find, opts) {
							report.MatchingExecutableComments++
						}
						state = sqlLexNormal
						if err := appendCode(' '); err != nil {
							return matches, err
						}
					}
				}
			}

		case sqlLexBacktickIdentifier, sqlLexDoubleQuotedIdentifier, sqlLexBracketIdentifier:
			if state == sqlLexDoubleQuotedIdentifier && !detector.dataStatement() && startsNoBackslashMode(b, reader) {
				return matches, fmt.Errorf("NO_BACKSLASH_ESCAPES at byte %d: %w", regionStart, ErrUnsupportedSQLReplaceContext)
			}
			if err := writeByte(b); err != nil {
				return matches, err
			}
			closeByte := byte('`')
			if state == sqlLexDoubleQuotedIdentifier {
				closeByte = '"'
			} else if state == sqlLexBracketIdentifier {
				closeByte = ']'
			}
			if b == '\\' && state != sqlLexBracketIdentifier {
				if escaped, escapeErr := reader.ReadByte(); escapeErr == nil {
					processed++
					if escaped == closeByte {
						return matches, fmt.Errorf("ambiguous quoted identifier at byte %d: %w", processed-2, ErrUnsupportedSQLReplaceContext)
					}
					if err := writeByte(escaped); err != nil {
						return matches, err
					}
				} else if !errors.Is(escapeErr, io.EOF) {
					return matches, escapeErr
				}
				break
			}
			if b == closeByte {
				if next, peekErr := reader.Peek(1); peekErr == nil && next[0] == closeByte {
					doubled, _ := reader.ReadByte()
					processed++
					if err := writeByte(doubled); err != nil {
						return matches, err
					}
					break
				}
				state = sqlLexNormal
				if err := appendCode(' '); err != nil {
					return matches, err
				}
			}

		default:
			switch b {
			case '-':
				if next, peekErr := reader.Peek(1); peekErr == nil && next[0] == '-' {
					if tail, _ := reader.Peek(2); len(tail) == 2 && tail[1] > ' ' {
						return matches, fmt.Errorf("ambiguous double dash at byte %d: %w", processed-1, ErrUnsupportedSQLReplaceContext)
					}
					report.Comments++
					if err := writeByte(b); err != nil {
						return matches, err
					}
					second, _ := reader.ReadByte()
					processed++
					if err := writeByte(second); err != nil {
						return matches, err
					}
					if err := appendCode(' '); err != nil {
						return matches, err
					}
					state = sqlLexLineComment
					break
				}
				if err := writeByte(b); err != nil {
					return matches, err
				}
				if err := appendCode(b); err != nil {
					return matches, err
				}

			case '#':
				if tail, _ := reader.Peek(1); len(tail) == 1 && (tail[0] == '>' || tail[0] == '-') {
					return matches, fmt.Errorf("ambiguous hash operator at byte %d: %w", processed-1, ErrUnsupportedSQLReplaceContext)
				}
				report.Comments++
				if err := writeByte(b); err != nil {
					return matches, err
				}
				if err := appendCode(' '); err != nil {
					return matches, err
				}
				state = sqlLexLineComment

			case '/':
				if next, peekErr := reader.Peek(1); peekErr == nil && next[0] == '*' {
					regionStart = processed - 1
					if err := writeByte(b); err != nil {
						return matches, err
					}
					second, _ := reader.ReadByte()
					processed++
					if err := writeByte(second); err != nil {
						return matches, err
					}
					if err := appendCode(' '); err != nil {
						return matches, err
					}
					state = sqlLexBlockComment
					blockDepth = 1
					marker, _ := reader.Peek(2)
					executable = bytes.HasPrefix(marker, []byte("!")) || bytes.EqualFold(marker, []byte("M!"))
					if executable {
						report.ExecutableComments++
						executableBody = executableBody[:0]
					} else {
						report.Comments++
					}
					break
				}
				if err := writeByte(b); err != nil {
					return matches, err
				}
				if err := appendCode(b); err != nil {
					return matches, err
				}

			case '`':
				report.QuotedRegions++
				regionStart = processed - 1
				if err := writeByte(b); err != nil {
					return matches, err
				}
				if err := appendCode(' '); err != nil {
					return matches, err
				}
				state = sqlLexBacktickIdentifier

			case '"':
				report.QuotedRegions++
				if err := flushCode(); err != nil {
					return matches, err
				}
				regionStart = processed - 1
				if err := writeByte(b); err != nil {
					return matches, err
				}
				if err := appendCode(' '); err != nil {
					return matches, err
				}
				state = sqlLexDoubleQuotedIdentifier

			case '[':
				report.QuotedRegions++
				regionStart = processed - 1
				if err := writeByte(b); err != nil {
					return matches, err
				}
				if err := appendCode(' '); err != nil {
					return matches, err
				}
				state = sqlLexBracketIdentifier

			case '$':
				if beginsSQLDollarQuote(reader) {
					return matches, fmt.Errorf("unsupported dollar quote at byte %d: %w", processed-1, ErrUnsupportedSQLReplaceContext)
				}
				if err := writeByte(b); err != nil {
					return matches, err
				}
				if err := appendCode(b); err != nil {
					return matches, err
				}

			case '\'':
				if err := flushCode(); err != nil {
					return matches, err
				}
				prefix := classifySQLLiteralPrefix(history)
				start := processed - 1
				decoded, raw, consumed, hasBackslash, literalErr := readSQLSingleQuotedLiteral(ctx, reader, mysql)
				processed += consumed
				if literalErr != nil {
					return matches, fmt.Errorf("SQL literal at byte %d: %w", start, literalErr)
				}
				if !detector.dataStatement() && bytes.Contains(bytes.ToUpper(decoded), []byte("NO_BACKSLASH_ESCAPES")) {
					return matches, fmt.Errorf("NO_BACKSLASH_ESCAPES at byte %d: %w", start, ErrUnsupportedSQLReplaceContext)
				}
				if prefix == sqlLiteralUnsupported {
					return matches, fmt.Errorf("unsupported literal prefix at byte %d: %w", start, ErrUnsupportedSQLReplaceContext)
				}
				if prefix == sqlLiteralOpaque {
					report.BinaryLiterals++
					if _, err := writer.Write(raw); err != nil {
						return matches, err
					}
					if err := appendCode(' '); err != nil {
						return matches, err
					}
					break
				}
				report.TextLiterals++
				if hasBackslash && !mysql && ambiguousLiteralMatch(raw, decoded, find, opts) {
					return matches, fmt.Errorf("escaped literal at byte %d requires a MySQL or MariaDB dump header: %w", start, ErrUnsupportedSQLReplaceContext)
				}
				next, count, replaceErr := replaceSQLLiteralDecoded(decoded, find, replacement, opts)
				if replaceErr != nil {
					return matches, fmt.Errorf("SQL literal at byte %d: %w", start, replaceErr)
				}
				if count == 0 {
					if _, err := writer.Write(raw); err != nil {
						return matches, err
					}
				} else {
					encoded, encodeErr := appendSQLSingleQuotedLiteral(nil, next, mysql)
					if encodeErr != nil {
						return matches, fmt.Errorf("encode SQL literal at byte %d: %w", start, encodeErr)
					}
					if _, err := writer.Write(encoded); err != nil {
						return matches, err
					}
					matches += int64(count)
				}
				if err := appendCode(' '); err != nil {
					return matches, err
				}
				reportProgress(false)

			default:
				if err := writeByte(b); err != nil {
					return matches, err
				}
				if err := appendCode(b); err != nil {
					return matches, err
				}
			}
		}
		reportProgress(false)
	}
}
