package analyze

import (
	"fmt"

	sqldelimiter "novera/internal/bigfile/plugins/sql/delimiter"
)

type clientHazard uint8

const (
	clientNoHazard clientHazard = iota
	clientBatchHazard
	clientDelimiterHazard
)

func clientHazardError(hazard clientHazard, offset int64) error {
	switch hazard {
	case clientBatchHazard:
		return fmt.Errorf("%w at byte %d: client-side batch or meta-command", ErrUnsupportedCompoundStatement, offset)
	case clientDelimiterHazard:
		return fmt.Errorf("%w at byte %d: client-side terminator command", ErrUnsupportedDelimiter, offset)
	default:
		return nil
	}
}

type clientLineState uint8

const (
	clientLineLeading clientLineState = iota
	clientLineToken
	clientLineAfterSet
	clientLineColumnType
	clientLineSecondToken
	clientLineSlash
	clientLineSlashTrailing
	clientLineBang
	clientLineDot
	clientLineIgnored
)

type clientStatementStarterClass uint8

const (
	clientStatementStarterUndecided clientStatementStarterClass = iota
	clientStatementStarterServerSQL
	clientStatementStarterUnknown
)

// clientCommandDetector consumes the committed, literal/comment-masked byte
// stream. It recognizes only line-oriented commands that can change statement
// ownership outside SQL grammar. Token and line state are fixed-sized, so a
// huge command line or a command split across read windows remains O(1) state.
type clientCommandDetector struct {
	createStatement    bool
	state              clientLineState
	token              [16]byte
	tokenLen           uint8
	overflow           bool
	continuedAmbiguous bool
	continuedStatement bool
	capturingStarter   bool
	statementStarter   clientStatementStarterClass
	ambiguousSameLine  bool
}

func (d *clientCommandDetector) Step(c byte, statementHasContent, compoundPrefixIrrelevant bool) clientHazard {
	if c == '\r' || c == '\n' {
		hazard := d.finishLine()
		d.resetLine()
		return hazard
	}
	// Literal and comment bytes have already been replaced with spaces by the
	// streaming masker, so every remaining semicolon is lexically live.
	if c == ';' {
		return d.finishStatementSegment(statementHasContent)
	}

	switch d.state {
	case clientLineLeading:
		if isHorizontalSQLSpace(c) {
			return clientNoHazard
		}
		switch c {
		case '/':
			d.state = clientLineSlash
		case '\\':
			return clientBatchHazard
		case '@':
			// SQL*Plus @file and @@file execute another script. Inside an
			// already-started multiline statement, line-leading @ can instead be
			// SQL Server variable syntax, so only a new statement is hazardous.
			if !statementHasContent {
				return clientBatchHazard
			}
			d.state = clientLineIgnored
		case '?':
			// mysql's statement-leading ? command is HELP shorthand. Preserve
			// placeholder-like punctuation inside an already-started statement.
			if !statementHasContent {
				return clientBatchHazard
			}
			d.state = clientLineIgnored
		case ':':
			return clientBatchHazard
		case '!':
			d.state = clientLineBang
		case '.':
			d.state = clientLineDot
		default:
			if isClientTokenByte(c) {
				d.state = clientLineToken
				d.continuedAmbiguous = statementHasContent && compoundPrefixIrrelevant
				d.continuedStatement = statementHasContent
				d.capturingStarter = !statementHasContent && d.statementStarter == clientStatementStarterUndecided
				d.appendToken(c)
			} else {
				d.state = clientLineIgnored
			}
		}
	case clientLineToken:
		if isClientTokenByte(c) {
			d.appendToken(c)
			return clientNoHazard
		}
		return d.finishFirstToken(c)
	case clientLineColumnType:
		if d.tokenLen == 0 && isHorizontalSQLSpace(c) {
			return clientNoHazard
		}
		if isClientTokenByte(c) {
			d.appendToken(c)
			return clientNoHazard
		}
		if !sqldelimiter.IsColumnType(d.tokenString()) {
			return clientBatchHazard
		}
		d.state = clientLineIgnored
	case clientLineAfterSet:
		if isHorizontalSQLSpace(c) {
			return clientNoHazard
		}
		if isClientTokenByte(c) {
			d.clearToken()
			d.state = clientLineSecondToken
			d.appendToken(c)
		} else {
			d.state = clientLineIgnored
		}
	case clientLineSecondToken:
		if isClientTokenByte(c) {
			d.appendToken(c)
			return clientNoHazard
		}
		if d.tokenString() == "term" && isHorizontalSQLSpace(c) {
			return clientDelimiterHazard
		}
		d.state = clientLineIgnored
	case clientLineSlash:
		if isHorizontalSQLSpace(c) {
			d.state = clientLineSlashTrailing
		} else {
			d.state = clientLineIgnored
		}
	case clientLineSlashTrailing:
		if !isHorizontalSQLSpace(c) {
			d.state = clientLineIgnored
		}
	case clientLineBang:
		if c == '!' || isASCIIAlpha(c) {
			return clientBatchHazard
		}
		d.state = clientLineIgnored
	case clientLineDot:
		if isASCIIAlpha(c) {
			return clientBatchHazard
		}
		d.state = clientLineIgnored
	}
	return clientNoHazard
}

func (d *clientCommandDetector) finishFirstToken(boundary byte) clientHazard {
	token := d.tokenString()
	if d.capturingStarter {
		d.createStatement = token == "create"
		if isKnownServerStatementStarter(token) {
			d.statementStarter = clientStatementStarterServerSQL
		} else {
			d.statementStarter = clientStatementStarterUnknown
		}
		d.capturingStarter = false
	}
	if isAlwaysClientToken(token) && d.createStatement && d.continuedStatement && isHorizontalSQLSpace(boundary) {
		d.state = clientLineColumnType
		d.clearToken()
		return clientNoHazard
	}
	if isAlwaysClientToken(token) || (!d.continuedStatement && isTopLevelClientToken(token)) {
		return clientBatchHazard
	}
	if token == "set" {
		if isHorizontalSQLSpace(boundary) {
			d.state = clientLineAfterSet
			d.clearToken()
			return clientNoHazard
		}
	}
	if (d.continuedAmbiguous || d.ambiguousSameLine) && isAmbiguousContinuedStarter(token) {
		return clientBatchHazard
	}
	d.state = clientLineIgnored
	return clientNoHazard
}

// isKnownServerStatementStarter is intentionally conservative. Tokens shared
// by server SQL and client command languages (SET, START, USE, CALL, EXECUTE,
// COPY, LOAD, SHOW, and similar commands) stay unknown. If such a physical-line
// segment is followed by a semicolon and a target statement on that same line,
// failing closed is safer than treating client-owned payload as independent SQL.
func isKnownServerStatementStarter(token string) bool {
	switch token {
	case "abort", "alter", "analyze", "attach", "audit", "backup", "begin", "binlog", "bulk", "cache",
		"check", "checkpoint", "checksum", "clone", "close", "cluster", "comment", "commit", "create",
		"dbcc", "deallocate", "declare", "delete", "deny", "detach", "discard", "disassociate", "do",
		"drop", "explain", "export", "fetch", "flashback", "flush", "grant", "handler", "import",
		"insert", "install", "kill", "listen", "lock", "merge", "move", "noaudit", "notify", "optimize",
		"pivot", "pragma", "prepare", "purge", "reassign", "refresh", "reindex", "release", "remove",
		"rename", "repair", "replace", "reset", "restart", "restore", "revoke", "rollback", "savepoint",
		"security", "select", "summarize", "truncate", "uncache", "undrop", "uninstall",
		"unlisten", "unlock", "unpivot", "update", "upsert", "vacuum", "values", "with":
		return true
	default:
		return false
	}
}

func (d *clientCommandDetector) finishStatementSegment(statementHasContent bool) clientHazard {
	var hazard clientHazard
	switch d.state {
	case clientLineColumnType:
		if !sqldelimiter.IsColumnType(d.tokenString()) {
			return clientBatchHazard
		}
	case clientLineToken:
		hazard = d.finishFirstToken(';')
	case clientLineSecondToken:
		if d.tokenString() == "term" {
			hazard = clientDelimiterHazard
		}
	}
	if hazard != clientNoHazard {
		return hazard
	}
	if statementHasContent && d.statementStarter == clientStatementStarterUnknown {
		// Sticky until the physical newline: an unknown client command owns its
		// whole line, so an intervening harmless-looking SQL segment cannot make
		// a later INSERT/CREATE safe.
		d.ambiguousSameLine = true
	}
	d.createStatement = false
	d.statementStarter = clientStatementStarterUndecided
	d.resetSegment()
	return clientNoHazard
}

func (d *clientCommandDetector) resetSegment() {
	d.state = clientLineLeading
	d.continuedAmbiguous = false
	d.continuedStatement = false
	d.capturingStarter = false
	d.clearToken()
}

func isAlwaysClientToken(token string) bool {
	switch token {
	case "go", "prompt", "rem", "remark":
		return true
	default:
		return false
	}
}

func isTopLevelClientToken(token string) bool {
	switch token {
	case "spool", "source", "host", "system", "tee", "pager", "input", "output":
		return true
	default:
		return false
	}
}

func (d *clientCommandDetector) finishLine() clientHazard {
	switch d.state {
	case clientLineColumnType:
		if !sqldelimiter.IsColumnType(d.tokenString()) {
			return clientBatchHazard
		}
	case clientLineToken:
		return d.finishFirstToken('\n')
	case clientLineSecondToken:
		if d.tokenString() == "term" {
			return clientDelimiterHazard
		}
	case clientLineSlash, clientLineSlashTrailing:
		return clientBatchHazard
	}
	return clientNoHazard
}

func (d *clientCommandDetector) Finish() clientHazard { return d.finishLine() }

func (d *clientCommandDetector) appendToken(c byte) {
	if int(d.tokenLen) < len(d.token) {
		d.token[d.tokenLen] = asciiLower(c)
		d.tokenLen++
	} else {
		d.overflow = true
	}
}

func (d *clientCommandDetector) tokenString() string {
	if d.overflow {
		return ""
	}
	return string(d.token[:d.tokenLen])
}

func (d *clientCommandDetector) clearToken() {
	d.tokenLen = 0
	d.overflow = false
}

func (d *clientCommandDetector) resetLine() {
	d.resetSegment()
	d.ambiguousSameLine = false
}

func (d *clientCommandDetector) AmbiguousSameLine() bool { return d.ambiguousSameLine }

func isAmbiguousContinuedStarter(token string) bool {
	switch token {
	case "insert", "create", "alter", "recreate", "replace", "begin", "declare", "do", "execute", "copy",
		"if", "loop", "while", "for", "repeat":
		return true
	default:
		return false
	}
}

func isClientTokenByte(c byte) bool {
	return isASCIIWord(c) || c == '$' || c >= 0x80
}

func isHorizontalSQLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\f' || c == '\v'
}
