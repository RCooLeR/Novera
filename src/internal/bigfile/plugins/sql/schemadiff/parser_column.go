package schemadiff

import (
	"fmt"
	"strings"
)

func parseColumn(entry []sqlToken) (Column, error) {
	if !isIdentifierToken(entry[0]) {
		return Column{}, fmt.Errorf("column entry does not begin with an identifier")
	}
	// Bare identifier tokens are substrings of the lexer's statement-sized
	// input string. Clone the name before retaining it in ParsedTable so a tiny
	// column name cannot keep an otherwise transient multi-megabyte DDL backing
	// allocation alive while the service charges only the name's visible bytes.
	name := strings.Clone(identifierValue(entry[0]))
	if name == "" {
		return Column{}, fmt.Errorf("empty column identifier is unsupported")
	}
	definition := entry[1:]
	if len(definition) == 0 {
		return Column{}, fmt.Errorf("column %q has no type or definition", name)
	}
	if definition[0].kind != tokenWord && definition[0].kind != tokenQuotedIdentifier {
		return Column{}, fmt.Errorf("column %q has an unsupported type token %q", name, definition[0].raw)
	}
	if err := validateColumnDefinition(name, definition); err != nil {
		return Column{}, err
	}
	return Column{
		Name:       name,
		Definition: renderTokens(definition),
		canonical:  canonicalTokens(definition, false),
		identity:   identifierTokenKey(entry[0]),
	}, nil
}

func validateColumnDefinition(name string, definition []sqlToken) error {
	pos, err := consumeColumnType(definition)
	if err != nil {
		return fmt.Errorf("column %q: %w", name, err)
	}
	for pos < len(definition) {
		next, err := consumeColumnClause(definition, pos)
		if err != nil {
			return fmt.Errorf("column %q: %w", name, err)
		}
		if next <= pos {
			return fmt.Errorf("column %q: parser made no progress near %q", name, definition[pos].raw)
		}
		pos = next
	}
	return nil
}

func consumeColumnType(tokens []sqlToken) (int, error) {
	if len(tokens) == 0 || tokens[0].kind != tokenWord {
		return 0, fmt.Errorf("unsupported or missing column type")
	}
	first := strings.ToLower(tokens[0].raw)
	if !knownTypeWords[first] {
		return 0, fmt.Errorf("unsupported column type %q", tokens[0].raw)
	}
	pos := 1
	for pos < len(tokens) {
		if tokens[pos].raw == "(" {
			close, err := matchingParen(tokens, pos)
			if err != nil {
				return 0, fmt.Errorf("type arguments: %w", err)
			}
			pos = close + 1
			continue
		}
		if tokens[pos].kind != tokenWord {
			break
		}
		word := strings.ToLower(tokens[pos].raw)
		if isColumnClauseStart(tokens, pos) {
			break
		}
		if !typeContinuationWords[word] {
			return 0, fmt.Errorf("unsupported type modifier or clause %q", tokens[pos].raw)
		}
		pos++
	}
	return pos, nil
}

func consumeColumnClause(tokens []sqlToken, pos int) (int, error) {
	if pos >= len(tokens) || tokens[pos].kind != tokenWord {
		return 0, fmt.Errorf("unsupported column clause near %q", tokens[pos].raw)
	}
	switch strings.ToLower(tokens[pos].raw) {
	case "not":
		if !tokenIsKeywordAt(tokens, pos+1, "null") {
			return 0, fmt.Errorf("unsupported NOT clause")
		}
		return consumeOptionalOnConflict(tokens, pos+2)
	case "null":
		return consumeOptionalOnConflict(tokens, pos+1)
	case "default":
		next, err := consumeDefaultExpression(tokens, pos+1)
		if err != nil {
			return 0, err
		}
		return next, nil
	case "primary":
		if !tokenIsKeywordAt(tokens, pos+1, "key") {
			return 0, fmt.Errorf("malformed PRIMARY KEY clause")
		}
		next := pos + 2
		for next < len(tokens) && (tokenIsKeywordAt(tokens, next, "asc") || tokenIsKeywordAt(tokens, next, "desc") || tokenIsKeywordAt(tokens, next, "autoincrement") || tokenIsKeywordAt(tokens, next, "auto_increment")) {
			next++
		}
		return consumeOptionalOnConflict(tokens, next)
	case "unique":
		next := pos + 1
		if tokenIsKeywordAt(tokens, next, "key") {
			next++
		}
		if tokenIsKeywordAt(tokens, next, "nulls") {
			next++
			if tokenIsKeywordAt(tokens, next, "not") {
				next++
			}
			if !tokenIsKeywordAt(tokens, next, "distinct") {
				return 0, fmt.Errorf("malformed UNIQUE NULLS clause")
			}
			next++
		}
		return consumeOptionalOnConflict(tokens, next)
	case "references":
		return consumeReferencesClause(tokens, pos+1)
	case "check":
		if pos+1 >= len(tokens) || tokens[pos+1].raw != "(" {
			return 0, fmt.Errorf("malformed CHECK clause")
		}
		close, err := matchingParen(tokens, pos+1)
		if err != nil {
			return 0, fmt.Errorf("CHECK clause: %w", err)
		}
		return consumeOptionalOnConflict(tokens, close+1)
	case "constraint":
		if pos+2 >= len(tokens) || !isIdentifierToken(tokens[pos+1]) {
			return 0, fmt.Errorf("truncated named constraint")
		}
		return consumeColumnClause(tokens, pos+2)
	case "generated":
		return consumeGeneratedClause(tokens, pos+1)
	case "as":
		return consumeGeneratedExpression(tokens, pos+1)
	case "collate":
		if pos+1 >= len(tokens) || !isIdentifierToken(tokens[pos+1]) {
			return 0, fmt.Errorf("truncated COLLATE clause")
		}
		return pos + 2, nil
	case "character":
		if !tokenIsKeywordAt(tokens, pos+1, "set") || pos+2 >= len(tokens) || !isIdentifierToken(tokens[pos+2]) {
			return 0, fmt.Errorf("truncated CHARACTER SET clause")
		}
		return pos + 3, nil
	case "auto_increment", "autoincrement", "visible", "invisible":
		return pos + 1, nil
	case "comment":
		if pos+1 >= len(tokens) || tokens[pos+1].kind != tokenString {
			return 0, fmt.Errorf("malformed COMMENT clause")
		}
		return pos + 2, nil
	case "on":
		if !tokenIsKeywordAt(tokens, pos+1, "update") {
			return 0, fmt.Errorf("unsupported ON clause")
		}
		return consumeDefaultExpression(tokens, pos+2)
	case "deferrable":
		return consumeOptionalInitially(tokens, pos+1)
	case "initially":
		if !tokenIsKeywordAt(tokens, pos+1, "deferred") && !tokenIsKeywordAt(tokens, pos+1, "immediate") {
			return 0, fmt.Errorf("malformed INITIALLY clause")
		}
		return pos + 2, nil
	case "column_format", "storage", "srid", "compression", "encoding", "statistics":
		if pos+1 >= len(tokens) || isColumnClauseStart(tokens, pos+1) {
			return 0, fmt.Errorf("truncated %s clause", strings.ToUpper(tokens[pos].raw))
		}
		return pos + 2, nil
	default:
		return 0, fmt.Errorf("unsupported column clause %q", tokens[pos].raw)
	}
}

func consumeDefaultExpression(tokens []sqlToken, pos int) (int, error) {
	if pos >= len(tokens) {
		return 0, fmt.Errorf("truncated expression")
	}
	if tokens[pos].raw == "+" || tokens[pos].raw == "-" {
		pos++
		if pos >= len(tokens) {
			return 0, fmt.Errorf("truncated signed expression")
		}
	}
	if tokens[pos].raw == "(" {
		close, err := matchingParen(tokens, pos)
		if err != nil {
			return 0, fmt.Errorf("expression: %w", err)
		}
		return close + 1, nil
	}
	if tokens[pos].kind != tokenWord && tokens[pos].kind != tokenQuotedIdentifier && tokens[pos].kind != tokenString && tokens[pos].kind != tokenNumber {
		return 0, fmt.Errorf("unsupported expression token %q", tokens[pos].raw)
	}
	next := pos + 1
	if tokens[pos].kind == tokenWord && isLiteralPrefix(tokens[pos].raw) && next < len(tokens) && tokens[next].kind == tokenString {
		next++
	}
	if next < len(tokens) && tokens[next].raw == "(" {
		close, err := matchingParen(tokens, next)
		if err != nil {
			return 0, fmt.Errorf("function expression: %w", err)
		}
		next = close + 1
	}
	if next < len(tokens) && tokens[next].raw == "::" {
		next++
		if next >= len(tokens) || !isIdentifierToken(tokens[next]) {
			return 0, fmt.Errorf("truncated cast expression")
		}
		if tokenIsKeywordAt(tokens, next, "character") && tokenIsKeywordAt(tokens, next+1, "varying") {
			next++
		}
		next++
	}
	return next, nil
}

func consumeGeneratedClause(tokens []sqlToken, pos int) (int, error) {
	if tokenIsKeywordAt(tokens, pos, "always") {
		pos++
	} else if tokenIsKeywordAt(tokens, pos, "by") && tokenIsKeywordAt(tokens, pos+1, "default") {
		pos += 2
	}
	if !tokenIsKeywordAt(tokens, pos, "as") {
		return 0, fmt.Errorf("truncated GENERATED clause")
	}
	pos++
	if tokenIsKeywordAt(tokens, pos, "identity") {
		pos++
		if pos < len(tokens) && tokens[pos].raw == "(" {
			close, err := matchingParen(tokens, pos)
			if err != nil {
				return 0, fmt.Errorf("identity options: %w", err)
			}
			pos = close + 1
		}
		return pos, nil
	}
	return consumeGeneratedExpression(tokens, pos)
}

func consumeGeneratedExpression(tokens []sqlToken, pos int) (int, error) {
	if pos >= len(tokens) || tokens[pos].raw != "(" {
		return 0, fmt.Errorf("generated expression must be parenthesized")
	}
	close, err := matchingParen(tokens, pos)
	if err != nil {
		return 0, fmt.Errorf("generated expression: %w", err)
	}
	next := close + 1
	if tokenIsKeywordAt(tokens, next, "stored") || tokenIsKeywordAt(tokens, next, "virtual") {
		next++
	}
	return next, nil
}

func consumeReferencesClause(tokens []sqlToken, pos int) (int, error) {
	_, _, next, err := parseIdentifierPath(tokens, pos)
	if err != nil {
		return 0, fmt.Errorf("REFERENCES clause: %w", err)
	}
	if next < len(tokens) && tokens[next].raw == "(" {
		close, err := matchingParen(tokens, next)
		if err != nil {
			return 0, fmt.Errorf("REFERENCES columns: %w", err)
		}
		next = close + 1
	}
	for next < len(tokens) {
		switch {
		case tokenIsKeywordAt(tokens, next, "match"):
			if next+1 >= len(tokens) || !tokenIsKeywordAt(tokens, next+1, "full") && !tokenIsKeywordAt(tokens, next+1, "partial") && !tokenIsKeywordAt(tokens, next+1, "simple") {
				return 0, fmt.Errorf("malformed REFERENCES MATCH clause")
			}
			next += 2
		case tokenIsKeywordAt(tokens, next, "on"):
			if !tokenIsKeywordAt(tokens, next+1, "delete") && !tokenIsKeywordAt(tokens, next+1, "update") {
				return 0, fmt.Errorf("malformed REFERENCES ON clause")
			}
			next += 2
			var err error
			next, err = consumeReferenceAction(tokens, next)
			if err != nil {
				return 0, err
			}
		case tokenIsKeywordAt(tokens, next, "not") && tokenIsKeywordAt(tokens, next+1, "deferrable"):
			next += 2
			next, err = consumeOptionalInitially(tokens, next)
			if err != nil {
				return 0, err
			}
		case tokenIsKeywordAt(tokens, next, "deferrable"):
			next++
			next, err = consumeOptionalInitially(tokens, next)
			if err != nil {
				return 0, err
			}
		case tokenIsKeywordAt(tokens, next, "initially"):
			next, err = consumeOptionalInitially(tokens, next)
			if err != nil {
				return 0, err
			}
		default:
			return next, nil
		}
	}
	return next, nil
}

func consumeReferenceAction(tokens []sqlToken, pos int) (int, error) {
	if tokenIsKeywordAt(tokens, pos, "cascade") || tokenIsKeywordAt(tokens, pos, "restrict") {
		return pos + 1, nil
	}
	if tokenIsKeywordAt(tokens, pos, "set") && (tokenIsKeywordAt(tokens, pos+1, "null") || tokenIsKeywordAt(tokens, pos+1, "default")) {
		return pos + 2, nil
	}
	if tokenIsKeywordAt(tokens, pos, "no") && tokenIsKeywordAt(tokens, pos+1, "action") {
		return pos + 2, nil
	}
	return 0, fmt.Errorf("unsupported REFERENCES action")
}

func consumeOptionalOnConflict(tokens []sqlToken, pos int) (int, error) {
	if !tokenIsKeywordAt(tokens, pos, "on") || !tokenIsKeywordAt(tokens, pos+1, "conflict") {
		return pos, nil
	}
	if pos+2 >= len(tokens) || !isIdentifierToken(tokens[pos+2]) {
		return 0, fmt.Errorf("malformed ON CONFLICT clause")
	}
	return pos + 3, nil
}

func consumeOptionalInitially(tokens []sqlToken, pos int) (int, error) {
	if !tokenIsKeywordAt(tokens, pos, "initially") {
		return pos, nil
	}
	if !tokenIsKeywordAt(tokens, pos+1, "deferred") && !tokenIsKeywordAt(tokens, pos+1, "immediate") {
		return 0, fmt.Errorf("malformed INITIALLY clause")
	}
	return pos + 2, nil
}

func isColumnClauseStart(tokens []sqlToken, pos int) bool {
	if pos < 0 || pos >= len(tokens) || tokens[pos].kind != tokenWord {
		return false
	}
	word := strings.ToLower(tokens[pos].raw)
	if word == "character" && !tokenIsKeywordAt(tokens, pos+1, "set") {
		return false
	}
	return columnClauseWords[word]
}

func isLiteralPrefix(value string) bool {
	switch strings.ToLower(value) {
	case "b", "e", "n", "x":
		return true
	default:
		return false
	}
}

var knownTypeWords = wordSet(`
	bigint bigserial binary bit blob bool boolean box bytea char character cidr clob date
	datetime dec decimal double enum float geometry geometrycollection inet int integer interval
	json jsonb line linestring long longblob longtext macaddr mediumblob mediumint mediumtext money
	national nchar numeric nvarchar point polygon real serial set smallint smallserial text time
	timestamp tinyblob tinyint tinytext uuid varbinary varchar xml year
`)

var typeContinuationWords = wordSet(`
	array binary character day hour int minute month precision signed second time to unsigned
	varchar varying with without year zerofill zone
`)

var columnClauseWords = wordSet(`
	as auto_increment autoincrement character check collate column_format comment compression
	constraint default deferrable encoding generated initially invisible not null on primary
	references srid statistics storage unique visible
`)
