package analyze

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

func matchFold(b []byte, pos int, word string) bool {
	if pos+len(word) > len(b) {
		return false
	}
	for j := 0; j < len(word); j++ {
		if asciiLower(b[pos+j]) != word[j] {
			return false
		}
	}
	return true
}

func skipSQLSpace(b []byte, pos int) int {
	for pos < len(b) {
		switch b[pos] {
		case ' ', '\t', '\r', '\n', '\f', '\v':
			pos++
		default:
			return pos
		}
	}
	return pos
}

func isBareIdentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '_' || c == '$' || c == '-' || c >= 0x80
}

// parseSQLIdentifier parses one identifier at b[pos]: a backtick- or
// double-quote-delimited name (with doubled delimiter escapes) or a bare run of
// identifier bytes. It returns the raw token range [start,end), delimiters
// included, and the position after it. ok is false if no identifier is present
// or a quoted token is truncated at a window edge.
func parseSQLIdentifier(b []byte, pos int) (start, end, next int, ok bool, err error) {
	if pos >= len(b) {
		return 0, 0, 0, false, nil
	}
	if quote := b[pos]; quote == '`' || quote == '"' {
		contentBytes := 0
		for i := pos + 1; i < len(b); i++ {
			if b[i] == quote {
				if i+1 < len(b) && b[i+1] == quote { // doubled delimiter escape
					contentBytes += 2
					if contentBytes > MaxIdentifierBytes {
						return 0, 0, 0, false, identifierLimitError(contentBytes)
					}
					i++
					continue
				}
				return pos, i + 1, i + 1, true, nil
			}
			contentBytes++
			if contentBytes > MaxIdentifierBytes {
				return 0, 0, 0, false, identifierLimitError(contentBytes)
			}
		}
		return 0, 0, 0, false, nil
	}
	i := pos
	for i < len(b) && isBareIdentByte(b[i]) {
		if i-pos >= MaxIdentifierBytes {
			return 0, 0, 0, false, identifierLimitError(i - pos + 1)
		}
		i++
	}
	if i == pos {
		return 0, 0, 0, false, nil
	}
	return pos, i, i, true, nil
}

type parsedTableRef struct {
	databaseStart int
	databaseEnd   int
	tableStart    int
	tableEnd      int
	qualified     bool
}

// parseDataStatement accepts the MySQL forms emitted by Quarry and mysqldump:
//
//	INSERT [LOW_PRIORITY|DELAYED|HIGH_PRIORITY] [IGNORE] INTO table
//	REPLACE [LOW_PRIORITY|DELAYED] INTO table
//
// INTO remains required by the analyzer contract. Requiring it prevents a
// misspelled modifier from being reinterpreted as a table name and changing
// extraction offsets. Every keyword is matched with both word boundaries.
func parseDataStatement(b []byte, k int, verb string) (parsedTableRef, int, bool, error) {
	if verb != "insert" && verb != "replace" {
		return parsedTableRef{}, 0, false, nil
	}
	if !hasKeywordBoundaries(b, k, len(verb)) || !matchFold(b, k, verb) {
		return parsedTableRef{}, 0, false, nil
	}
	p, ok := requireSQLSpaceAfter(b, k+len(verb))
	if !ok {
		return parsedTableRef{}, 0, false, nil
	}

	if verb == "insert" {
		if next, matched := matchAnyKeyword(b, p, "low_priority", "delayed", "high_priority"); matched {
			p, ok = requireSQLSpaceAfter(b, next)
			if !ok {
				return parsedTableRef{}, 0, false, nil
			}
		}
		if next, matched := matchKeyword(b, p, "ignore"); matched {
			p, ok = requireSQLSpaceAfter(b, next)
			if !ok {
				return parsedTableRef{}, 0, false, nil
			}
		}
	} else if next, matched := matchAnyKeyword(b, p, "low_priority", "delayed"); matched {
		p, ok = requireSQLSpaceAfter(b, next)
		if !ok {
			return parsedTableRef{}, 0, false, nil
		}
	}

	next, matched := matchKeyword(b, p, "into")
	if !matched {
		return parsedTableRef{}, 0, false, nil
	}
	p, ok = requireSQLSpaceAfter(b, next)
	if !ok {
		return parsedTableRef{}, 0, false, nil
	}
	if verb == "insert" {
		if _, reserved := matchAnyKeyword(b, p, "only", "table", "directory"); reserved {
			// PostgreSQL ONLY is ambiguous with a valid unquoted MySQL table named
			// ONLY, while Hive TABLE/DIRECTORY are target introducers rather than
			// identities. Fail through target-prefix ownership instead of retaining
			// any of these keywords as the wrong table name.
			return parsedTableRef{}, 0, false, nil
		}
	}

	s1, e1, n1, ok1, err := parseSQLIdentifier(b, p)
	if err != nil {
		return parsedTableRef{}, 0, false, err
	}
	if !ok1 {
		return parsedTableRef{}, 0, false, nil
	}
	ref := parsedTableRef{tableStart: s1, tableEnd: e1}
	q := skipSQLSpace(b, n1)
	if q >= len(b) {
		return parsedTableRef{}, 0, false, nil
	}
	if b[q] != '.' {
		return ref, n1, true, nil
	}
	p = skipSQLSpace(b, q+1)
	s2, e2, n2, ok2, err := parseSQLIdentifier(b, p)
	if err != nil {
		return parsedTableRef{}, 0, false, err
	}
	if !ok2 {
		return parsedTableRef{}, 0, false, nil
	}
	ref.databaseStart = s1
	ref.databaseEnd = e1
	ref.tableStart = s2
	ref.tableEnd = e2
	ref.qualified = true
	q = skipSQLSpace(b, n2)
	if q >= len(b) || b[q] == '.' {
		return parsedTableRef{}, 0, false, nil
	}
	return ref, n2, true, nil
}

func requireSQLSpaceAfter(b []byte, pos int) (int, bool) {
	next := skipSQLSpace(b, pos)
	return next, next > pos
}

func matchKeyword(b []byte, pos int, word string) (int, bool) {
	if !matchFold(b, pos, word) || !hasKeywordBoundaries(b, pos, len(word)) {
		return pos, false
	}
	return pos + len(word), true
}

func matchAnyKeyword(b []byte, pos int, words ...string) (int, bool) {
	for _, word := range words {
		if next, ok := matchKeyword(b, pos, word); ok {
			return next, true
		}
	}
	return pos, false
}

func hasKeywordBoundaries(b []byte, pos int, length int) bool {
	if pos < 0 || length <= 0 || pos+length > len(b) {
		return false
	}
	return (pos == 0 || !isBareIdentByte(b[pos-1])) &&
		(pos+length == len(b) || !isBareIdentByte(b[pos+length]))
}

func matchStartsBeforeLimit(match []int, processLimit int) bool {
	return len(match) >= 2 && match[0] >= 0 && match[0] < processLimit
}

// Repeated DML usually references a small set of names. Cache only exact
// source spellings that already passed the byte limit and UTF-8 checks.
func (s *regionBoundaryState) identifier(raw []byte) (string, error) {
	if name, ok := s.names[string(raw)]; ok {
		return name, nil
	}
	name, err := normalizeIdentifier(raw)
	if err == nil && len(s.names) < 128 && len(raw) <= 128 {
		if s.names == nil {
			s.names = make(map[string]string)
		}
		s.names[string(raw)] = name
	}
	return name, err
}

func (s *regionBoundaryState) normalizeTableReference(window []byte, ref parsedTableRef) (string, string, error) {
	if ref.tableStart < 0 || ref.tableEnd < ref.tableStart || ref.tableEnd > len(window) {
		return "", "", errors.New("invalid SQL table identifier range")
	}
	name, err := s.identifier(window[ref.tableStart:ref.tableEnd])
	if err != nil {
		return "", "", err
	}
	if name == "" {
		return "", "", fmt.Errorf("%w: empty table identifier cannot be selected", ErrAmbiguousStatement)
	}
	database := ""
	if ref.qualified {
		if ref.databaseStart < 0 || ref.databaseEnd < ref.databaseStart || ref.databaseEnd > len(window) {
			return "", "", errors.New("invalid SQL database identifier range")
		}
		database, err = s.identifier(window[ref.databaseStart:ref.databaseEnd])
		if err != nil {
			return "", "", err
		}
		if database == "" {
			return "", "", fmt.Errorf("%w: empty database qualifier cannot be distinguished from an unqualified table", ErrAmbiguousStatement)
		}
	}
	return database, name, nil
}

func displayTableName(database string, table string) string {
	if database == "" {
		return table
	}
	return quoteDisplayIdentifier(database) + "." + quoteDisplayIdentifier(table)
}

func quoteDisplayIdentifier(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func normalizeIdentifier(value []byte) (string, error) {
	raw := bytes.TrimSpace(value)
	content := raw
	quote := byte(0)
	if len(raw) >= 2 && (raw[0] == '`' || raw[0] == '"') && raw[len(raw)-1] == raw[0] {
		content = raw[1 : len(raw)-1]
		quote = raw[0]
	}
	if len(content) > MaxIdentifierBytes {
		return "", identifierLimitError(len(content))
	}
	if !utf8.Valid(content) {
		return "", fmt.Errorf("%w: %w", ErrUnsupportedLexicalConstruct, ErrInvalidIdentifierEncoding)
	}
	if quote != 0 && bytes.IndexByte(content, quote) >= 0 {
		return string(bytes.ReplaceAll(content, []byte{quote, quote}, []byte{quote})), nil
	}
	return string(content), nil
}

func normalizeStatsName(value []byte) (string, error) {
	name, err := normalizeIdentifier(value)
	if err != nil {
		return "", err
	}
	return strings.ToLower(name), nil
}

func identifierLimitError(observed int) error {
	return &LimitError{Kind: LimitIdentifierBytes, Limit: MaxIdentifierBytes, Observed: observed}
}

func tablePrimaryOffset(table Table) int64 {
	switch {
	case table.CreateOffset >= 0:
		return table.CreateOffset
	case table.InsertOffset >= 0:
		return table.InsertOffset
	default:
		return 1<<62 - 1
	}
}
