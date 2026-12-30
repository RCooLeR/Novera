package datatools

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/transform"
)

// Analysis, SQL extraction and CSV export must agree about statement ownership.
// Retain only a prefix in analysis mode. COPY payloads stay opaque to the lexer.
type dumpScanner struct {
	ctx          context.Context
	br           *bufio.Reader
	offset       int64
	prefixOnly   bool
	seenTable    bool
	seenUse      bool
	lineStart    bool
	seenSQL      bool
	restriction  string
	unrestricted bool
}

func newDumpScanner(ctx context.Context, r io.Reader, prefixOnly bool) *dumpScanner {
	return &dumpScanner{ctx: ctx, br: bufio.NewReaderSize(transform.NewReader(r, encoding.UTF8Validator), 64<<10), prefixOnly: prefixOnly, lineStart: true}
}

type dumpStatement struct {
	text, kind, table, suffix string
	start                     int64
}

func (d *dumpScanner) next() (dumpStatement, error) {
	var stmt dumpStatement
	text, start, err := d.readStatement()
	if text == "" {
		if err == io.EOF && d.restriction != "" && !d.unrestricted {
			return stmt, errors.New("missing pg_dump unrestrict command")
		}
		return stmt, err
	}
	if d.unrestricted {
		return stmt, fmt.Errorf("SQL after pg_dump unrestrict at byte %d", start)
	}
	d.seenSQL = true
	stmt.text, stmt.start = text, start
	if e := stmt.classify(); e != nil {
		return stmt, fmt.Errorf("at byte %d: %w", start, e)
	}
	if stmt.kind == "use" {
		if d.seenUse || d.seenTable {
			return stmt, errors.New("database changes within a dump are unsupported; export one database at a time")
		}
		d.seenUse = true
	}
	if stmt.table != "" {
		d.seenTable = true
	}
	return stmt, err
}

func (d *dumpScanner) readStatement() (string, int64, error) {
	var statement strings.Builder
	var quote byte
	var block, line, escape, mysqlIdentifier, escapedQuote bool
	var start int64
	for {
		if d.offset%4096 == 0 {
			if err := checkContext(d.ctx); err != nil {
				return "", 0, err
			}
		}
		c, err := d.br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) && (statement.Len() > 0 || block) {
				return statement.String(), start, fmt.Errorf("truncated SQL statement or comment at byte %d", start)
			}
			return "", 0, err
		}
		d.offset++
		lineStart := d.lineStart
		d.lineStart = c == '\n'
		if c == 0 {
			return "", 0, errors.New("SQL tools require UTF-8 text without NUL bytes")
		}
		var next byte
		if strings.IndexByte("/*-$\r", c) >= 0 || d.offset == 1 {
			if b, _ := d.br.Peek(1); len(b) > 0 {
				next = b[0]
			}
		}
		if d.offset == 1 && c == 0xef && next == 0xbb {
			if tail, _ := d.br.Peek(2); string(tail) == "\xbb\xbf" {
				d.br.Discard(2)
				d.offset += 2
				d.lineStart = true
				continue
			}
		}
		if c == '\r' && next != '\n' {
			return "", 0, fmt.Errorf("bare carriage return in dump at byte %d", d.offset-1)
		}
		if line {
			if c == '\n' {
				line = false
			}
			if statement.Len() == 0 {
				continue
			}
		} else if block {
			if c == '/' && next == '*' {
				return "", 0, fmt.Errorf("unsupported nested comment at byte %d", d.offset-1)
			}
			if c == '*' && next == '/' {
				block = false
				d.br.Discard(1)
				d.offset++
				if statement.Len() == 0 {
					continue
				}
				if statement.Len() >= maxSQLStatementBytes {
					return "", 0, ErrSQLStatementTooLong
				}
				if !d.prefixOnly || statement.Len() < maxSQLHeaderBytes {
					statement.WriteByte('*')
				}
				c = '/'
			}
			if statement.Len() == 0 {
				continue
			}
		} else if quote != 0 {
			if escapedQuote && c == ';' {
				return "", 0, fmt.Errorf("ambiguous statement boundary after escaped quote at byte %d", d.offset-1)
			}
			if escape {
				escapedQuote = escapedQuote || c == quote
				escape = false
			} else if c == '\\' && quote == '\'' {
				// A backslash may be literal in SQLite and PostgreSQL. Never
				// guess whether the following quote ends this statement.
				if !mysqlIdentifier || d.restriction != "" {
					return "", 0, fmt.Errorf("ambiguous string escape at byte %d; use a backtick-quoted MySQL dump or PostgreSQL text COPY", d.offset-1)
				}
				escape = true
			} else if c == quote {
				quote = 0
				escapedQuote = false
			}
		} else {
			switch {
			case c == '#' || c == '-' && next == '-':
				if c == '-' {
					if marker, _ := d.br.Peek(2); len(marker) == 2 && marker[1] > ' ' {
						return "", 0, fmt.Errorf("ambiguous double dash at byte %d", d.offset-1)
					}
				}
				line = true
				if statement.Len() == 0 {
					continue
				}
			case c == '/' && next == '*':
				if marker, _ := d.br.Peek(3); len(marker) >= 2 && (marker[1] == '!' || strings.EqualFold(string(marker), "*M!")) {
					if err := d.checkDirective(); err != nil {
						return "", 0, err
					}
				}
				block = true
				// Consume the opening star so /*/ cannot also close this block.
				d.br.Discard(1)
				d.offset++
				if statement.Len() == 0 {
					continue
				}
				if statement.Len() >= maxSQLStatementBytes {
					return "", 0, ErrSQLStatementTooLong
				}
				if !d.prefixOnly || statement.Len() < maxSQLHeaderBytes {
					statement.WriteByte('/')
				}
				c = '*'
			case c == '\'' || c == '"' || c == '`':
				quote = c
				if c == '`' {
					mysqlIdentifier = true
				}
			case c == '\\' && lineStart && statement.Len() == 0:
				if err := d.readRestriction(); err != nil {
					return "", 0, err
				}
				continue
			case c == '\\' || c == '$' && (next == '$' || d.dollarQuote()):
				return "", 0, fmt.Errorf("unsupported SQL client command or dollar quote at byte %d", d.offset-1)
			case statement.Len() == 0 && (c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ';'):
				continue
			}
		}
		if statement.Len() == 0 {
			start = d.offset - 1
		}
		if statement.Len() >= maxSQLStatementBytes {
			return "", 0, ErrSQLStatementTooLong
		}
		if !d.prefixOnly || statement.Len() < maxSQLHeaderBytes {
			statement.WriteByte(c)
		}
		if c == ';' && quote == 0 && !block && !line {
			return statement.String(), start, nil
		}
	}
}

var restrictionLine = regexp.MustCompile("^(restrict|unrestrict)[ \\t]+([A-Za-z0-9]{1,512})[ \\t]*(?:\\r?\\n)?$")

func writeRestriction(w io.Writer, command, key string) error {
	if key == "" {
		return nil
	}
	return writeAll(w, []byte("\\"+command+" "+key+"\n"))
}

// Only recognize one matched pair around the whole dump. Extract and split
// restore these guards around each table, never copying arbitrary commands.
func (d *dumpScanner) readRestriction() error {
	start := d.offset - 1
	line, err := readBoundedSQLLine(d.ctx, d.br, 1024)
	d.offset += int64(len(line))
	if err != nil && err != io.EOF {
		return err
	}
	d.lineStart = true
	match := restrictionLine.FindSubmatch(line)
	if match != nil && !d.unrestricted {
		key := string(match[2])
		if string(match[1]) == "restrict" {
			if !d.seenSQL && d.restriction == "" {
				d.restriction = key
				return nil
			}
		} else if key == d.restriction {
			d.unrestricted = true
			return nil
		}
	}
	return fmt.Errorf("unsupported SQL client command or invalid pg_dump restriction at byte %d", start)
}

func (d *dumpScanner) dollarQuote() bool {
	b, _ := d.br.Peek(128)
	for i, c := range b {
		if c == '$' {
			return i > 0
		}
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 128 || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return len(b) == 128
}

// Only tolerate familiar standalone session directives, never hidden DDL/DML
// or syntax changes that would invalidate subsequent string boundaries.
func (d *dumpScanner) checkDirective() error {
	peek, _ := d.br.Peek(4096)
	end := strings.Index(string(peek), "*/")
	if end >= 0 {
		directive := strings.ToUpper(string(peek[:end]))
		if (safeDumpDirective.MatchString(directive) || cleanupKeys.MatchString("/"+directive+"*/;")) && !strings.Contains(directive, "NO_BACKSLASH_ESCAPES") && !strings.Contains(directive, ";") {
			return nil
		}
	}
	return fmt.Errorf("unsupported executable SQL comment at byte %d", d.offset-1)
}

var safeDumpDirective = regexp.MustCompile("^(?:\\*![0-9]*\\s+SET\\s+|\\*(?:M)?!999999\\\\- ENABLE THE SANDBOX MODE\\s*$)")

func (d *dumpScanner) copyRows(table string, visit func([]byte, bool) error) error {
	for header := true; ; header = false {
		raw, err := readBoundedSQLLine(d.ctx, d.br, maxSQLLogicalLineBytes)
		d.offset += int64(len(raw))
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		line := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		if strings.ContainsAny(line, "\x00\r") {
			return errors.New("invalid control byte in COPY text")
		}
		if header {
			if strings.TrimSpace(line) != "" {
				return errors.New("COPY FROM stdin requires a line break before data")
			}
		} else if len(raw) > 0 {
			end := line == "\\."
			if visit != nil {
				if e := visit(raw, end); e != nil {
					return e
				}
			}
			if end {
				d.lineStart = true
				return nil
			}
		}
		if err != nil {
			return fmt.Errorf("truncated COPY block for table %q: missing \\. terminator", table)
		}
	}
}

var (
	dumpSessionChange    = regexp.MustCompile("(?i)^(?:USE\\b|SET\\s+(?:(?:LOCAL|SESSION)\\s+)?SEARCH_PATH\\b)")
	dumpPrefix           = regexp.MustCompile("(?is)^(CREATE\\s+(?:(?:UNLOGGED|TEMP|(?:(?:LOCAL|GLOBAL)\\s+)?TEMPORARY)\\s+)?TABLE(?:\\s+IF\\s+NOT\\s+EXISTS)?|INSERT\\s+(?:IGNORE\\s+)?INTO|COPY|ALTER\\s+TABLE(?:\\s+IF\\s+EXISTS)?(?:\\s+ONLY)?|CREATE\\s+(?:UNIQUE\\s+)?INDEX\\s+(?:\\w+|\"[^\"]+\"|\x60[^\x60]+\x60)\\s+ON(?:\\s+ONLY)?)\\s+")
	unsupportedPrefix    = regexp.MustCompile("(?is)^(?:INSERT|REPLACE|COPY|DELIMITER|DO|WITH|CREATE\\s+(?:OR\\s+REPLACE\\s+)?(?:(?:\\w+\\s+)*(?:TABLE|INDEX)|TRIGGER|PROCEDURE|FUNCTION|DEFINER|RULE|EVENT)|ALTER\\s+TABLE)\\b")
	indexMethod          = regexp.MustCompile("(?i)^USING\\s+[a-z_][a-z_0-9]*\\s*\\(")
	dumpIdentifier       = regexp.MustCompile("^(?:[\\pL\\pN_$]+|\"(?:[^\"]|\"\")+\"|\x60(?:[^\x60]|\x60\x60)+\x60)")
	simpleDumpIdentifier = regexp.MustCompile("^[\\pL\\pN_$]+$")
)

func readIdentifier(s string) (string, string, error) {
	name := dumpIdentifier.FindString(s)
	if name == "" || len(name) > 512 || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n\t") {
		return "", "", errors.New("unsupported or oversized SQL identifier")
	}
	rest := strings.TrimLeft(s[len(name):], " \t\r\n")
	if name[0] == '"' || name[0] == '`' {
		q := name[:1]
		name = strings.ReplaceAll(name[1:len(name)-1], q+q, q)
	}
	return name, rest, nil
}

func tableIdentifier(s string) (string, string, error) {
	var parts []string
	for {
		name, rest, err := readIdentifier(s)
		if err != nil {
			return "", "", err
		}
		if !simpleDumpIdentifier.MatchString(name) {
			name = "\"" + strings.ReplaceAll(name, "\"", "\"\"") + "\""
		}
		// Do not retain a whole statement through a short identifier slice.
		parts = append(parts, strings.Clone(name))
		if !strings.HasPrefix(rest, ".") {
			return strings.Join(parts, "."), rest, nil
		}
		if len(parts) > 1 {
			return "", "", errors.New("only database.table qualification is supported")
		}
		s = strings.TrimLeft(rest[1:], " \t\r\n")
	}
}

func (s *dumpStatement) classify() error {
	prefix := dumpPrefix.FindString(s.text)
	if prefix == "" {
		if unsupportedPrefix.MatchString(s.text) {
			return errors.New("unsupported statement in dump; use plain CREATE TABLE, INSERT INTO VALUES or COPY FROM stdin")
		}
		if dumpSessionChange.MatchString(s.text) {
			s.kind = "use"
			return nil
		}
		fields := strings.Fields(s.text[:min(len(s.text), 64)])
		if len(fields) > 0 {
			switch strings.ToUpper(fields[0]) {
			case "SET":
				if strings.Contains(strings.ToUpper(s.text), "NO_BACKSLASH_ESCAPES") {
					return errors.New("NO_BACKSLASH_ESCAPES dumps are unsupported")
				}
			}
		}
		return nil
	}
	var err error
	s.table, s.suffix, err = tableIdentifier(s.text[len(prefix):])
	if err != nil {
		return err
	}
	switch strings.ToUpper(strings.Fields(prefix)[0]) {
	case "COPY":
		s.kind = "copy"
		_, _, err = s.columns()
	case "INSERT":
		s.kind = "insert"
		if s.suffix == "" || s.suffix[0] != '(' && !strings.HasPrefix(strings.ToUpper(s.suffix[:min(6, len(s.suffix))]), "VALUES") {
			return errors.New("only plain INSERT INTO ... VALUES is supported")
		}
	case "CREATE":
		if strings.Contains(strings.ToUpper(prefix), "INDEX") {
			s.kind = "index"
			if indexMethod.MatchString(s.suffix) {
				break
			}
		} else {
			s.kind = "create"
		}
		if !strings.HasPrefix(s.suffix, "(") {
			return errors.New("unsupported CREATE statement or incomplete table identifier")
		}
	case "ALTER":
		if s.suffix == "" || !(s.suffix[0] >= 'a' && s.suffix[0] <= 'z' || s.suffix[0] >= 'A' && s.suffix[0] <= 'Z') {
			return errors.New("unsupported ALTER TABLE statement or incomplete table identifier")
		}
		s.kind = "alter"
	}
	return err
}

var copySuffix = regexp.MustCompile("(?i)^FROM\\s+stdin\\s*;$")
var valuesPrefix = regexp.MustCompile("(?i)^VALUES\\s*")

func (s dumpStatement) columns() ([]string, string, error) {
	tail := s.suffix
	var names []string
	if strings.HasPrefix(tail, "(") {
		for {
			name, rest, err := readIdentifier(strings.TrimLeft(tail[1:], " \t\r\n"))
			if err != nil {
				return nil, "", err
			}
			if len(names) >= 1024 {
				return nil, "", errors.New("dump exceeds 1024 columns")
			}
			names = append(names, name)
			if strings.HasPrefix(rest, ")") {
				tail = strings.TrimLeft(rest[1:], " \t\r\n")
				break
			}
			if !strings.HasPrefix(rest, ",") {
				return nil, "", errors.New("invalid dump column list")
			}
			tail = rest
		}
	}
	if s.kind == "copy" {
		if !copySuffix.MatchString(tail) {
			return nil, "", errors.New("only text COPY FROM stdin without options is supported")
		}
	} else if prefix := valuesPrefix.FindString(tail); prefix != "" {
		tail = tail[len(prefix):]
	} else {
		return nil, "", errors.New("expected INSERT VALUES")
	}
	return names, tail, nil
}
