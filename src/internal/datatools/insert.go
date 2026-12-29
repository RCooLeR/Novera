package datatools

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var plainNumber = regexp.MustCompile("^[+-]?(?:[0-9]+(?:\\.[0-9]*)?|\\.[0-9]+)(?:[eE][+-]?[0-9]+)?$")

// Decode only literal VALUES tuples. SQL expressions, trailing clauses and
// dialect-specific escapes must never turn into plausible, incorrect cells.
func parseSQLValues(s string, emit func([]string) error) error {
	for {
		if !strings.HasPrefix(s, "(") {
			return errors.New("expected a VALUES tuple")
		}
		var fields []string
		for {
			if len(fields) >= 1024 {
				return errors.New("dump exceeds 1024 columns")
			}
			field, tail, err := parseDumpLiteral(strings.TrimLeft(s[1:], " \t\r\n"))
			if err != nil {
				return fmt.Errorf("column %d: %w", len(fields)+1, err)
			}
			fields = append(fields, field)
			s = strings.TrimLeft(tail, " \t\r\n")
			if strings.HasPrefix(s, ")") {
				break
			}
			if !strings.HasPrefix(s, ",") {
				return errors.New("expected a comma or closing parenthesis after a literal")
			}
		}
		if err := emit(fields); err != nil {
			return err
		}
		s = strings.TrimLeft(s[1:], " \t\r\n")
		if s == ";" {
			return nil
		}
		if !strings.HasPrefix(s, ",") {
			return errors.New("unsupported trailing clause after VALUES")
		}
		s = strings.TrimLeft(s[1:], " \t\r\n")
	}
}

func parseDumpLiteral(s string) (string, string, error) {
	if !strings.HasPrefix(s, "'") {
		end := strings.IndexAny(s, ",)")
		if end >= 0 {
			token := strings.Trim(s[:end], " \t\r\n")
			if strings.EqualFold(token, "NULL") {
				return "\\N", s[end:], nil
			}
			if plainNumber.MatchString(token) || strings.EqualFold(token, "TRUE") || strings.EqualFold(token, "FALSE") {
				return token, s[end:], nil
			}
		}
		return "", "", errors.New("expected a number, NULL, boolean or single-quoted string")
	}
	var field strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\'':
			if i+1 >= len(s) || s[i+1] != '\'' {
				return escapeNullMarker(field.String()), s[i+1:], nil
			}
			i++
		case '\\':
			i++
			if i == len(s) {
				return "", "", errors.New("unfinished string escape")
			}
			switch s[i] {
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case '0':
				c = 0
			case 'b':
				c = '\b'
			case 'Z':
				c = 26
			case '\'', '"', '\\':
				c = s[i]
			default:
				return "", "", errors.New("unsupported MySQL string escape")
			}
		}
		field.WriteByte(c)
	}
	return "", "", errors.New("unfinished string literal")
}

// Reserve \N for NULL. Prefix literal values matching one or more slashes
// followed by N with one more slash so the mapping stays reversible.
func escapeNullMarker(s string) string {
	if strings.HasPrefix(s, "\\") && strings.TrimLeft(s, "\\") == "N" {
		return "\\" + s
	}
	return s
}
