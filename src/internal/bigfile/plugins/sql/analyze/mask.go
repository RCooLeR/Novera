package analyze

import (
	"bytes"
	"context"
	"fmt"
	"strings"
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
	mode    maskMode
	strings StringMode
	sqlMode SQLModeGuard
	wordEnd bool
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
	openingOffset       int64
	opaqueUntil         int64
	versionedDefiners   int
	restrictionKey      string
	restrictionClosed   bool
	restrictionOffset   int64
}

// maskSQLLiteralsAndComments masks SQL string literals and comments in `in`,
// writing into `scratch` (reused and grown as needed, eliminating a per-chunk
// allocation). It resumes from `st` and returns the masked slice plus the lexer
// state as of index `stateAt` (clamped), which the caller carries to the next
// window so constructs that span the chunk boundary stay masked. Newlines are
// preserved so offset/line bookkeeping is unaffected.
func maskSQLLiteralsAndComments(ctx context.Context, in, scratch []byte, st maskState, stateAt int, runs *[]valueRun, origins ...int64) ([]byte, maskState, error) {
	var base int64
	if len(origins) > 0 {
		base = origins[0]
	}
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
	sqlMode := st.sqlMode
	wordEnd := st.wordEnd
	openingOffset, opaqueUntil, versionedDefiners := st.openingOffset, st.opaqueUntil, st.versionedDefiners
	restrictionKey, restrictionClosed, restrictionOffset := st.restrictionKey, st.restrictionClosed, st.restrictionOffset
	lexicalError := func(index int, reason string) error {
		return fmt.Errorf("%w at byte %d: %s", ErrUnsupportedLexicalConstruct, base+int64(index), reason)
	}
	clientCommandError := func(index int, reason string) error {
		return fmt.Errorf("%w at byte %d: %s", ErrUnsupportedCompoundStatement, base+int64(index), reason)
	}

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
				mode: mode, strings: st.strings, sqlMode: sqlMode, escaped: escaped, prevStar: prevStar, blockJustOpened: blockJustOpened,
				justExited: justExited, prevQ: prevQ, prevE: prevE, wordEnd: wordEnd,
				lineHasContent: lineHasContent, statementHasContent: statementHasContent,
				openingOffset: openingOffset, opaqueUntil: opaqueUntil, versionedDefiners: versionedDefiners,
				restrictionKey: restrictionKey, restrictionClosed: restrictionClosed, restrictionOffset: restrictionOffset,
			}
			captured = true
		}
		c := out[i]
		if base+int64(i) < opaqueUntil {
			if c == '\n' || c == '\r' {
				lineHasContent = false
			} else {
				out[i] = ' '
			}
			continue
		}
		if sqlMode.Step(c, mode == modeNormal || mode == modeBlockComment || mode == modeBacktick) {
			return out, st, lexicalError(i, "NO_BACKSLASH_ESCAPES changes string boundaries")
		}
		lineLeading := !lineHasContent
		if c == '\n' || c == '\r' {
			lineHasContent = false
		} else if !isSQLSpace(c) {
			lineHasContent = true
		}
		switch mode {
		case modeNormal:
			if restrictionClosed && !isSQLSpace(c) && !(c == '-' && i+1 < len(in) && in[i+1] == '-') && !(c == '/' && i+1 < len(in) && in[i+1] == '*') && c != '#' {
				return out, st, lexicalError(i, "SQL after pg_dump unrestrict command")
			}
			if c == '\\' && lineLeading && !statementHasContent && i < stateAt {
				end := bytes.IndexByte(in[i:], '\n')
				if end < 0 {
					end = len(in) - i
				}
				if end > 530 {
					return out, st, clientCommandError(i, "oversized SQL client command")
				}
				line := in[i : i+end]
				for index, c := range line {
					if c >= 0x80 || c < ' ' && c != '\t' && c != '\r' || c == '\r' && index != len(line)-1 {
						return out, st, clientCommandError(i, "unsupported whitespace in pg_dump restriction command")
					}
				}
				fields := strings.Fields(string(line))
				if len(fields) != 2 || len(fields[1]) > 512 || !alphanumericRestriction(fields[1]) {
					return out, st, clientCommandError(i, "unsupported SQL client command or invalid pg_dump restriction")
				}
				switch {
				case fields[0] == "\\restrict" && restrictionKey == "" && !restrictionClosed:
					restrictionKey, restrictionOffset = fields[1], base+int64(i)
				case fields[0] == "\\unrestrict" && restrictionKey == fields[1] && !restrictionClosed:
					restrictionClosed = true
				default:
					return out, st, clientCommandError(i, "unmatched pg_dump restriction command")
				}
				out[i], mode, openingOffset = ' ', modeLineComment, base+int64(i)
				continue
			}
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
			if c == '\'' && prevE && st.strings == StandardStrings {
				return out, st, lexicalError(i, "PostgreSQL escape strings require explicit conversion")
			}
			prevE = false
			if c == '\'' && prevQ {
				return out, st, lexicalError(i, "Oracle q-quoted literal")
			}
			prevQ = false
			switch c {
			case '(':
				statementHasContent = true
				end := min(len(out), i+checkInterval-i%checkInterval)
				if !captured {
					end = min(end, stateAt)
				}
				if st.strings == StandardStrings || sqlMode.InAssignment() {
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
				// Never let an identifier parser skip a quoted target as trivia
				// and claim the next keyword as its table name.
				out[i] = '?'
				mode, escaped = modeSingleQuote, false
				openingOffset = base + int64(i)
			case '"':
				// Preserve structural double quotes so PostgreSQL/SQLite-style
				// identifiers remain parseable; their contents are still masked.
				statementHasContent = true
				mode, escaped = modeDoubleQuote, false
				openingOffset = base + int64(i)
			case '`':
				// Preserve structural ticks but mask all identifier contents.
				statementHasContent = true
				mode = modeBacktick
				openingOffset = base + int64(i)
			case '[':
				return out, st, lexicalError(i, "bracket-quoted construct")
			case '#':
				if !lineLeading || statementHasContent {
					return out, st, lexicalError(i, "ambiguous inline '#' comment or operator")
				}
				out[i] = ' '
				mode = modeLineComment
			case '-':
				if i+1 < len(out) && out[i+1] == '-' {
					if i+2 < len(out) && !isSQLSpace(out[i+2]) {
						return out, st, lexicalError(i, "'--' without separating whitespace")
					}
					out[i] = ' '
					mode = modeLineComment
				} else {
					statementHasContent = true
				}
			case '/':
				if i+1 < len(out) && out[i+1] == '*' {
					if i < stateAt && !statementHasContent {
						if end, ok := safeVersionedView(in, i); ok {
							opaqueUntil, versionedDefiners = base+int64(end), versionedDefiners+1
							out[i] = ' '
							continue
						}
					}
					// Bytes at/after stateAt are retained as lookahead and will be
					// rescanned. Defer classification there so a safe directive arriving
					// one byte at a time is not rejected before its closing */ is visible.
					if i < stateAt {
						switch {
						case i+2 < len(out) && out[i+2] == '+':
							if !statementHasContent {
								return out, st, lexicalError(i, "detached optimizer comment")
							}
						case i+2 < len(out) && out[i+2] == '!':
							if !bytes.HasPrefix(out[i+3:], []byte("999999\\- enable the sandbox mode */")) && !safeExecutableComment(out, i+3, statementHasContent) {
								return out, st, lexicalError(i, "executable SQL comment can own table data")
							}
						case i+3 < len(out) && (out[i+2] == 'm' || out[i+2] == 'M') && out[i+3] == '!':
							if !bytes.HasPrefix(out[i+4:], []byte("999999\\- enable the sandbox mode */")) && !safeExecutableComment(out, i+4, statementHasContent) {
								return out, st, lexicalError(i, "MariaDB executable SQL comment can own table data")
							}
						}
					}
					out[i] = ' '
					mode, prevStar, blockJustOpened = modeBlockComment, false, true
					openingOffset = base + int64(i)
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
			case c == '\\' && st.strings != StandardStrings:
				if st.strings == UnknownStrings && i < stateAt && i+1 < len(in) && in[i+1] == '\'' &&
					(!wordEnd || i+2 == len(in) || !WordContinuation(in[i+2])) {
					return out, st, fmt.Errorf("%w: ambiguous backslash before quote without a dump header", ErrUnsupportedLexicalConstruct)
				}
				escaped = true
			case c == '\'':
				mode, justExited = modeNormal, c
			case lineHasContent && !sqlMode.InAssignment():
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
			wordEnd = WordContinuation(in[i])
		case modeDoubleQuote:
			// Leave only a possible terminal delimiter visible. If the next byte
			// is another quote, normal-mode handling masks both as escaped content.
			switch {
			case escaped:
				escaped = false
				if c != '\n' && c != '\r' {
					out[i] = ' '
				}
			case c == '\\' && st.strings != StandardStrings:
				if st.strings == UnknownStrings && i < stateAt && i+1 < len(in) && in[i+1] == '"' {
					return out, st, fmt.Errorf("%w: ambiguous backslash before double quote", ErrUnsupportedLexicalConstruct)
				}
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
			if c == '\r' && i < stateAt && (i+1 == len(in) || in[i+1] != '\n') {
				return out, st, lexicalError(i, "bare carriage return in line comment")
			}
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
				return out, st, lexicalError(i, "nested block comment")
			} else {
				prevStar = c == '*'
			}
		}
	}
	if !captured {
		atState = maskState{
			mode: mode, strings: st.strings, sqlMode: sqlMode, escaped: escaped, prevStar: prevStar, blockJustOpened: blockJustOpened,
			justExited: justExited, prevQ: prevQ, prevE: prevE, wordEnd: wordEnd,
			lineHasContent: lineHasContent, statementHasContent: statementHasContent,
			openingOffset: openingOffset, opaqueUntil: opaqueUntil, versionedDefiners: versionedDefiners,
			restrictionKey: restrictionKey, restrictionClosed: restrictionClosed, restrictionOffset: restrictionOffset,
		}
	}
	return out, atState, nil
}

func alphanumericRestriction(key string) bool {
	if key == "" {
		return false
	}
	for i := range key {
		c := key[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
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
	case "if", "default", "partition", "invisible", "visible", "with", "srid", "tablespace":
		if !inline {
			return false
		}
	case "not":
		if !inline {
			return false
		}
		for pos < len(b) && isSQLSpace(b[pos]) {
			pos++
		}
		if len(b)-pos < len("ENFORCED") || !bytes.EqualFold(b[pos:pos+len("ENFORCED")], []byte("ENFORCED")) {
			return false
		}
		pos += len("ENFORCED")
		if pos < len(b) && !isSQLSpace(b[pos]) && b[pos] != '*' {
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
