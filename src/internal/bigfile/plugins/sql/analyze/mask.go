package analyze

import (
	"bytes"
	"context"
	"fmt"
)

// maskMode is the SQL lexer state carried across analysis windows. Without it,
// a string literal or comment larger than one chunk would leave the next window
// starting mid-literal with the opening quote out of view, so blob contents
// (e.g. text that looks like CREATE TABLE / INSERT INTO, or a stray apostrophe)
// would be scanned as live SQL — producing phantom tables or dropping real ones,
// which then corrupts the byte ranges used by extract/split.
type maskMode uint8

const (
	modeNormal maskMode = iota
	modeSingleQuote
	modeDoubleQuote
	modeBacktick
	modeLineComment
	modeBlockComment
)

type maskState struct {
	mode            maskMode
	standardStrings bool
	// escaped: inside a quote, the previous byte was an escaping backslash, so
	// this byte is literal and cannot close the quote.
	escaped bool
	// prevStar: inside a block comment, the previous byte was '*', so a '/' now
	// closes the comment.
	prevStar bool
	// blockJustOpened prevents the '*' in the opening delimiter from also being
	// reused as the '*' in a closing delimiter (the invalid overlap in "/*/").
	blockJustOpened bool
	// justExited: the quote byte that just closed a string; if the next byte
	// repeats it, it was a doubled-quote escape ('', "", or ``) and we re-enter.
	justExited byte
	// prevQ records an immediately preceding q/Q in normal SQL. Oracle's q'...'
	// quoting cannot be safely masked without remembering its chosen delimiter,
	// so the opener is rejected explicitly even when split across windows.
	prevQ bool
	prevE bool
	// lineHasContent and statementHasContent disambiguate MySQL's '#' comments
	// from PostgreSQL's live '#' operators. Hash comments are accepted only on
	// an otherwise blank physical line between top-level statements.
	lineHasContent      bool
	statementHasContent bool
}

// maskSQLLiteralsAndComments masks SQL string literals and comments in `in`,
// writing into `scratch` (reused and grown as needed, eliminating a per-chunk
// allocation). It resumes from `st` and returns the masked slice plus the lexer
// state as of index `stateAt` (clamped), which the caller carries to the next
// window so constructs that span the chunk boundary stay masked. Newlines are
// preserved so offset/line bookkeeping is unaffected.
func maskSQLLiteralsAndComments(ctx context.Context, in, scratch []byte, st maskState, stateAt int, runs *[]valueRun) ([]byte, maskState, error) {
	out := append(scratch[:0], in...)
	if err := ctx.Err(); err != nil {
		return out, st, err
	}
	if stateAt < 0 {
		stateAt = 0
	}
	mode := st.mode
	escaped := st.escaped
	prevStar := st.prevStar
	blockJustOpened := st.blockJustOpened
	justExited := st.justExited
	prevQ := st.prevQ
	prevE := st.prevE
	lineHasContent := st.lineHasContent
	statementHasContent := st.statementHasContent

	atState := st
	captured := stateAt == 0

	const checkInterval = 64 * 1024
	for i := 0; i < len(out); i++ {
		if i%checkInterval == 0 {
			if err := ctx.Err(); err != nil {
				return out, st, err
			}
		}
		if !captured && i >= stateAt {
			atState = maskState{
				mode: mode, standardStrings: st.standardStrings, escaped: escaped, prevStar: prevStar, blockJustOpened: blockJustOpened,
				justExited: justExited, prevQ: prevQ, prevE: prevE,
				lineHasContent: lineHasContent, statementHasContent: statementHasContent,
			}
			captured = true
		}
		c := out[i]
		lineLeading := !lineHasContent
		if c == '\n' || c == '\r' {
			lineHasContent = false
		} else if !isSQLSpace(c) {
			lineHasContent = true
		}
		switch mode {
		case modeNormal:
			if justExited != 0 {
				q := justExited
				justExited = 0
				if c == q { // doubled quote: re-enter the string
					// Backtick delimiters stay visible so the statement parsers can
					// recover target ranges. A doubled pair is identifier content,
					// though, so hide both bytes when they share this window. Across
					// a carry seam, justExited still keeps following content masked.
					if (q == '`' || q == '"') && i > 0 {
						out[i-1] = ' '
					}
					if c != '\n' && c != '\r' {
						out[i] = ' '
					}
					switch q {
					case '\'':
						mode = modeSingleQuote
					case '"':
						mode = modeDoubleQuote
					default:
						mode = modeBacktick
					}
					prevQ = false
					continue
				}
			}
			if c == '\'' && prevE && st.standardStrings {
				return out, st, fmt.Errorf("%w: PostgreSQL escape strings require explicit conversion", ErrUnsupportedLexicalConstruct)
			}
			prevE = false
			if c == '\'' && prevQ {
				return out, st, fmt.Errorf("%w: Oracle q-quoted literal", ErrUnsupportedLexicalConstruct)
			}
			prevQ = false
			switch c {
			case '(':
				statementHasContent = true
				end := min(len(out), i+checkInterval-i%checkInterval)
				if !captured {
					end = min(end, stateAt)
				}
				if st.standardStrings {
					continue
				}
				run := maskValues(in[:end], out, i)
				// Only retain long runs and never record uncommitted lookahead.
				if run.end-run.start >= 256 && run.end <= stateAt {
					*runs = append(*runs, run)
				}
				i = run.end - 1
			case '\'':
				statementHasContent = true
				out[i] = ' '
				mode, escaped = modeSingleQuote, false
			case '"':
				// Preserve structural double quotes so PostgreSQL/SQLite-style
				// identifiers remain parseable; their contents are still masked.
				statementHasContent = true
				mode, escaped = modeDoubleQuote, false
			case '`':
				// Preserve structural ticks but mask all identifier contents.
				statementHasContent = true
				mode = modeBacktick
			case '[':
				return out, st, fmt.Errorf("%w: bracket-quoted construct", ErrUnsupportedLexicalConstruct)
			case '#':
				if !lineLeading || statementHasContent {
					return out, st, fmt.Errorf("%w: ambiguous inline '#' comment or operator", ErrUnsupportedLexicalConstruct)
				}
				out[i] = ' '
				mode = modeLineComment
			case '-':
				if i+1 < len(out) && out[i+1] == '-' {
					if i+2 < len(out) && !isSQLSpace(out[i+2]) {
						return out, st, fmt.Errorf("%w: '--' without separating whitespace", ErrUnsupportedLexicalConstruct)
					}
					out[i] = ' '
					mode = modeLineComment
				} else {
					statementHasContent = true
				}
			case '/':
				if i+1 < len(out) && out[i+1] == '*' {
					// Bytes at/after stateAt are retained as lookahead and will be
					// rescanned. Defer classification there so a safe directive arriving
					// one byte at a time is not rejected before its closing */ is visible.
					if i < stateAt {
						switch {
						case i+2 < len(out) && out[i+2] == '+':
							if !statementHasContent {
								return out, st, fmt.Errorf("%w: detached optimizer comment", ErrUnsupportedLexicalConstruct)
							}
						case i+2 < len(out) && out[i+2] == '!':
							if !safeExecutableComment(out, i+3, statementHasContent) {
								return out, st, fmt.Errorf("%w: executable SQL comment can own table data", ErrUnsupportedLexicalConstruct)
							}
						case i+3 < len(out) && (out[i+2] == 'm' || out[i+2] == 'M') && out[i+3] == '!':
							if !bytes.HasPrefix(out[i+4:], []byte("999999\\- enable the sandbox mode */")) && !safeExecutableComment(out, i+4, statementHasContent) {
								return out, st, fmt.Errorf("%w: MariaDB executable SQL comment can own table data", ErrUnsupportedLexicalConstruct)
							}
						}
					}
					out[i] = ' '
					mode, prevStar, blockJustOpened = modeBlockComment, false, true
				} else {
					statementHasContent = true
				}
			case ';':
				statementHasContent = false
			default:
				prevQ = c == 'q' || c == 'Q'
				prevE = c == 'e' || c == 'E'
				if !isSQLSpace(c) {
					statementHasContent = true
				}
			}
		case modeSingleQuote:
			if c != '\n' && c != '\r' {
				out[i] = ' '
			}
			switch {
			case escaped:
				escaped = false
			case c == '\\' && !st.standardStrings:
				escaped = true
			case c == '\'':
				mode, justExited = modeNormal, c
			case lineHasContent:
				// Plain literal bytes cannot change this state. Stop before
				// the next lexer snapshot, cancellation check or special byte.
				end := min(len(out), i+checkInterval-i%checkInterval)
				if !captured {
					end = min(end, stateAt)
				}
				for i+1 < end {
					b := out[i+1]
					if b == '\'' || b == '\\' || b == '\n' || b == '\r' {
						break
					}
					i++
					out[i] = ' '
				}
			}
		case modeDoubleQuote:
			// Leave only a possible terminal delimiter visible. If the next byte
			// is another quote, normal-mode handling masks both as escaped content.
			switch {
			case escaped:
				escaped = false
				if c != '\n' && c != '\r' {
					out[i] = ' '
				}
			case c == '\\' && !st.standardStrings:
				escaped = true
				out[i] = ' '
			case c == '"':
				mode, justExited = modeNormal, c
			default:
				if c != '\n' && c != '\r' {
					out[i] = ' '
				}
			}
		case modeBacktick:
			if c == '`' {
				mode, justExited = modeNormal, c
			} else if c != '\n' && c != '\r' {
				out[i] = ' '
			}
		case modeLineComment:
			if c == '\n' || c == '\r' {
				mode = modeNormal
			} else {
				out[i] = ' '
			}
		case modeBlockComment:
			if c != '\n' && c != '\r' {
				out[i] = ' '
			}
			if blockJustOpened {
				blockJustOpened = false
				prevStar = false
				continue
			}
			if c == '/' && prevStar {
				mode, prevStar, blockJustOpened = modeNormal, false, false
			} else if c == '/' && i+1 < len(out) && out[i+1] == '*' {
				return out, st, fmt.Errorf("%w: nested block comment", ErrUnsupportedLexicalConstruct)
			} else {
				prevStar = c == '*'
			}
		}
	}
	if !captured {
		atState = maskState{
			mode: mode, standardStrings: st.standardStrings, escaped: escaped, prevStar: prevStar, blockJustOpened: blockJustOpened,
			justExited: justExited, prevQ: prevQ, prevE: prevE,
			lineHasContent: lineHasContent, statementHasContent: statementHasContent,
		}
	}
	return out, atState, nil
}

// safeExecutableComment permits common versioned dump directives. Only
// known prefixes are accepted, and the entire block must fit in the carry
// window without any other statements or data-bearing keywords.
func safeExecutableComment(b []byte, pos int, inline bool) bool {
	for pos < len(b) && b[pos] >= '0' && b[pos] <= '9' {
		pos++
	}
	for pos < len(b) && isSQLSpace(b[pos]) {
		pos++
	}
	start := pos
	for pos < len(b) && isCompoundWordByte(b[pos]) {
		pos++
		if pos-start > 16 {
			return false
		}
	}
	if pos == len(b) {
		return false
	}
	switch string(bytes.ToLower(b[start:pos])) {
	case "set", "alter", "drop", "analyze":
	case "create":
		for pos < len(b) && isSQLSpace(b[pos]) {
			pos++
		}
		if len(b)-pos <= 4 || !bytes.EqualFold(b[pos:pos+4], []byte("view")) || !isSQLSpace(b[pos+4]) {
			return false
		}
		pos += 4
	case "if", "default", "partition", "invisible", "visible", "with":
		if !inline {
			return false
		}
	case "":
		// MySQL's GTID assignment can contain a version-gated plus.
		if !inline || !bytes.HasPrefix(b[pos:], []byte("'+'")) {
			return false
		}
	default:
		return false
	}

	var quote byte
	escaped := false
	justExited := byte(0)
	var word [16]byte
	wordLen := 0
	overflow := false
	finishWord := func() bool {
		if wordLen == 0 && !overflow {
			return false
		}
		hazard := !overflow && (string(word[:wordLen]) == "create" || string(word[:wordLen]) == "insert" || string(word[:wordLen]) == "replace")
		wordLen = 0
		overflow = false
		return hazard
	}

	for ; pos < len(b); pos++ {
		c := b[pos]
		// Block comments terminate even if the text looks like a string.
		if c == '*' && pos+1 < len(b) && b[pos+1] == '/' {
			return quote == 0 && !finishWord()
		}
		if c == '/' && pos+1 < len(b) && b[pos+1] == '*' {
			return false
		}
		if quote != 0 {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == quote:
				quote = 0
				justExited = c
			}
			continue
		}
		if justExited != 0 {
			closed := justExited
			justExited = 0
			if c == closed {
				quote = closed
				continue
			}
		}
		if c == ';' {
			return false
		}
		switch c {
		case '\'', '"', '`':
			if finishWord() {
				return false
			}
			quote = c
			escaped = false
		default:
			if isCompoundWordByte(c) {
				if wordLen < len(word) {
					word[wordLen] = asciiLower(c)
					wordLen++
				} else {
					overflow = true
				}
			} else if finishWord() {
				return false
			}
		}
	}
	return false
}

func (s maskState) hasUnterminatedConstruct() bool {
	switch s.mode {
	case modeSingleQuote, modeDoubleQuote, modeBacktick, modeBlockComment:
		return true
	default:
		return false
	}
}
