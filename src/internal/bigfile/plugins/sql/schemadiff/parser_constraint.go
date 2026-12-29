package schemadiff

import (
	"fmt"
	"strings"
)

var tableElementKeywords = wordSet(`
	action asc btree cascade check comment conflict constraint default deferrable deferred delete
	desc distinct foreign full fulltext hash immediate include index initially inherit invisible key
	match no not null nulls on parser partial primary references restrict set simple spatial unique
	update using visible where with
`)

func validateTableElement(entry []sqlToken, kind schemaEntryKind) error {
	start := 0
	if tokenIsKeywordAt(entry, 0, "constraint") {
		if len(entry) < 3 || !isIdentifierToken(entry[1]) {
			return fmt.Errorf("named CONSTRAINT is truncated")
		}
		start = 2
	}
	if start >= len(entry) || entry[start].kind != tokenWord {
		return fmt.Errorf("table constraint type is missing")
	}
	first := strings.ToLower(entry[start].raw)
	switch first {
	case "primary":
		if !tokenIsKeywordAt(entry, start+1, "key") {
			return fmt.Errorf("PRIMARY KEY constraint is truncated")
		}
		return validateIndexElement(entry, start+2, false)
	case "foreign":
		if !tokenIsKeywordAt(entry, start+1, "key") {
			return fmt.Errorf("FOREIGN KEY constraint is truncated")
		}
		return validateForeignKeyElement(entry, start+2)
	case "check":
		return validateCheckElement(entry, start+1)
	case "unique":
		next := start + 1
		allowName := false
		if tokenIsKeywordAt(entry, next, "key") || tokenIsKeywordAt(entry, next, "index") {
			next++
			allowName = true
		}
		return validateIndexElement(entry, next, allowName)
	case "key", "index", "fulltext", "spatial":
		if kind != entryIndex {
			return fmt.Errorf("index definition is truncated")
		}
		next := start + 1
		if first == "fulltext" || first == "spatial" {
			if tokenIsKeywordAt(entry, next, "key") || tokenIsKeywordAt(entry, next, "index") {
				next++
			}
		}
		return validateIndexElement(entry, next, true)
	default:
		return fmt.Errorf("unsupported table constraint or index type %q", entry[start].raw)
	}
}

func validateIndexElement(entry []sqlToken, pos int, allowName bool) error {
	if allowName && pos < len(entry) && isIdentifierToken(entry[pos]) && !tokenIsKeywordAt(entry, pos, "using") && entry[pos].raw != "(" {
		pos++
	}
	if tokenIsKeywordAt(entry, pos, "using") {
		if pos+1 >= len(entry) || !isIdentifierToken(entry[pos+1]) {
			return fmt.Errorf("index USING method is truncated")
		}
		pos += 2
	}
	if tokenIsKeywordAt(entry, pos, "nulls") {
		pos++
		if tokenIsKeywordAt(entry, pos, "not") {
			pos++
		}
		if !tokenIsKeywordAt(entry, pos, "distinct") {
			return fmt.Errorf("index NULLS clause is malformed")
		}
		pos++
	}
	if pos >= len(entry) || entry[pos].raw != "(" {
		return fmt.Errorf("index column list is missing")
	}
	close, err := matchingParen(entry, pos)
	if err != nil {
		return fmt.Errorf("index column list: %w", err)
	}
	return validateIndexTail(entry, close+1)
}

func validateIndexTail(entry []sqlToken, pos int) error {
	for pos < len(entry) {
		switch {
		case tokenIsKeywordAt(entry, pos, "using"):
			if pos+1 >= len(entry) || !isIdentifierToken(entry[pos+1]) {
				return fmt.Errorf("index USING method is truncated")
			}
			pos += 2
		case tokenIsKeywordAt(entry, pos, "key_block_size"):
			pos++
			if pos < len(entry) && entry[pos].raw == "=" {
				pos++
			}
			if pos >= len(entry) || entry[pos].kind != tokenNumber {
				return fmt.Errorf("KEY_BLOCK_SIZE value is missing")
			}
			pos++
		case tokenIsKeywordAt(entry, pos, "with") && tokenIsKeywordAt(entry, pos+1, "parser"):
			if pos+2 >= len(entry) || !isIdentifierToken(entry[pos+2]) {
				return fmt.Errorf("WITH PARSER value is missing")
			}
			pos += 3
		case tokenIsKeywordAt(entry, pos, "with") && pos+1 < len(entry) && entry[pos+1].raw == "(":
			close, err := matchingParen(entry, pos+1)
			if err != nil {
				return fmt.Errorf("index WITH options: %w", err)
			}
			pos = close + 1
		case tokenIsKeywordAt(entry, pos, "include") && pos+1 < len(entry) && entry[pos+1].raw == "(":
			close, err := matchingParen(entry, pos+1)
			if err != nil {
				return fmt.Errorf("index INCLUDE columns: %w", err)
			}
			pos = close + 1
		case tokenIsKeywordAt(entry, pos, "comment"):
			if pos+1 >= len(entry) || entry[pos+1].kind != tokenString {
				return fmt.Errorf("index COMMENT value is missing")
			}
			pos += 2
		case tokenIsKeywordAt(entry, pos, "visible") || tokenIsKeywordAt(entry, pos, "invisible"):
			pos++
		default:
			return fmt.Errorf("unsupported index clause %q", entry[pos].raw)
		}
	}
	return nil
}

func validateForeignKeyElement(entry []sqlToken, pos int) error {
	if pos < len(entry) && isIdentifierToken(entry[pos]) && entry[pos].raw != "(" {
		pos++
	}
	if pos >= len(entry) || entry[pos].raw != "(" {
		return fmt.Errorf("FOREIGN KEY column list is missing")
	}
	close, err := matchingParen(entry, pos)
	if err != nil {
		return fmt.Errorf("FOREIGN KEY column list: %w", err)
	}
	pos = close + 1
	if !tokenIsKeywordAt(entry, pos, "references") {
		return fmt.Errorf("FOREIGN KEY REFERENCES clause is missing")
	}
	end, err := consumeReferencesClause(entry, pos+1)
	if err != nil {
		return err
	}
	if end != len(entry) {
		return fmt.Errorf("unsupported FOREIGN KEY clause %q", entry[end].raw)
	}
	return nil
}

func validateCheckElement(entry []sqlToken, pos int) error {
	if pos >= len(entry) || entry[pos].raw != "(" {
		return fmt.Errorf("CHECK expression is missing")
	}
	close, err := matchingParen(entry, pos)
	if err != nil {
		return fmt.Errorf("CHECK expression: %w", err)
	}
	pos = close + 1
	if tokenIsKeywordAt(entry, pos, "no") && tokenIsKeywordAt(entry, pos+1, "inherit") {
		pos += 2
	}
	if tokenIsKeywordAt(entry, pos, "not") && tokenIsKeywordAt(entry, pos+1, "enforced") {
		pos += 2
	} else if tokenIsKeywordAt(entry, pos, "enforced") {
		pos++
	}
	if pos != len(entry) {
		return fmt.Errorf("unsupported CHECK clause %q", entry[pos].raw)
	}
	return nil
}
