package db

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var errQueryResultByteLimit = errors.New("query result byte limit reached")

// Metadata must be exact. For query previews, retain only complete UTF-8
// characters or a bounded binary prefix and charge the escaped JSON cost.
type boundedTextScanner struct {
	value       string
	null        bool
	binary      bool
	clipped     bool
	queryValue  bool
	limit       int
	label       string
	nullText    string
	budgetUsed  *int64
	budgetLimit int64
}

func (s *boundedTextScanner) Scan(src any) error {
	s.value = ""
	s.null = src == nil
	s.binary = false
	s.clipped = false

	var text string
	switch value := src.(type) {
	case nil:
		text = s.nullText
	case string:
		if len(value) > s.limit && !s.queryValue {
			return s.oversized()
		}
		if !utf8.ValidString(value) {
			if s.queryValue {
				s.clipped = len(value) > s.limit
				return s.scanBinary([]byte(value[:min(s.limit, len(value))]))
			}
			return fmt.Errorf("%s is not valid UTF-8", s.label)
		}
		text = value
	case []byte:
		if len(value) > s.limit && !s.queryValue {
			return s.oversized()
		}
		if s.queryValue {
			return s.scanBinary(value)
		}
		text = string(value)
	case time.Time:
		text = value.Format(time.RFC3339Nano)
	case float32:
		text = strconv.FormatFloat(float64(value), 'f', -1, 32)
	case int64:
		text = strconv.FormatInt(value, 10)
	case float64:
		text = strconv.FormatFloat(value, 'f', -1, 64)
	case bool:
		text = strconv.FormatBool(value)
	default:
		return fmt.Errorf("%s has unsupported database type %T", s.label, src)
	}
	if len(text) > s.limit {
		if !s.queryValue {
			return s.oversized()
		}
		end := s.limit
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end]
		s.clipped = true
	}
	if s.budgetUsed != nil {
		cost := jsonStringCost(text) + 1
		if cost > s.budgetLimit-*s.budgetUsed {
			return errQueryResultByteLimit
		}
		*s.budgetUsed += cost
	}
	// SQLite's callback lends us text only for the duration of this row.
	if s.queryValue {
		text = strings.Clone(text)
	}
	s.value = text
	return nil
}

func (s *boundedTextScanner) oversized() error {
	return fmt.Errorf("%s exceeds the %d-byte limit", s.label, s.limit)
}

// Hex is printable ASCII with no JSON escapes. Check its exact encoded cost
// before allocating so a legitimate binary value up to the cell limit fits.
func (s *boundedTextScanner) scanBinary(value []byte) error {
	if len(value) > s.limit {
		s.clipped = true
		value = value[:s.limit]
	}
	cost := int64(5 + hex.EncodedLen(len(value))) // prefix, quotes and comma
	if s.budgetUsed != nil {
		if cost > s.budgetLimit-*s.budgetUsed {
			return errQueryResultByteLimit
		}
		*s.budgetUsed += cost
	}
	s.value = "0x" + hex.EncodeToString(value)
	s.binary = true
	return nil
}

// Account for JSON escaping (including HTML-safe characters) without
// allocating a second copy of the entire result during each budget check.
func jsonStringCost(text string) int64 {
	cost := int64(len(text)) + 2
	for _, r := range text {
		switch r {
		case '"', '\\', '\b', '\f', '\n', '\r', '\t':
			cost++
		case '<', '>', '&':
			cost += 5
		case '\u2028', '\u2029':
			cost += 3
		default:
			if r < 0x20 {
				cost += 5
			}
		}
	}
	return cost
}

// JSON may escape every input byte as a six-byte \uXXXX sequence. This upper
// bound also covers quotes around the string and invalid UTF-8 replacement.
func conservativeJSONStringBytesForLength(length int) int64 {
	return int64(length)*6 + 2
}

func queryHeaderBudget(columns []string) (int64, error) {
	if len(columns) > maxQueryColumns {
		return 0, fmt.Errorf("query returned %d columns; limit is %d", len(columns), maxQueryColumns)
	}
	used := int64(512) // fixed QueryResult object fields and array punctuation
	for index, name := range columns {
		if len(name) > maxQueryColumnNameBytes {
			return 0, fmt.Errorf("query column %d name exceeds the %d-byte limit", index+1, maxQueryColumnNameBytes)
		}
		if !utf8.ValidString(name) {
			return 0, fmt.Errorf("query column %d name is not valid UTF-8", index+1)
		}
		cost := jsonStringCost(name) + 8
		if cost > maxQueryResultBytes-used {
			return 0, fmt.Errorf("query column metadata exceeds the %d-byte result limit", maxQueryResultBytes)
		}
		used += cost
	}
	return used, nil
}

func consumeMetadataBudget(used *int64, values ...string) error {
	for _, value := range values {
		cost := conservativeJSONStringBytesForLength(len(value)) + 32
		if *used > maxMetadataBytes || cost > maxMetadataBytes-*used {
			return fmt.Errorf("database metadata exceeds the %d-byte limit", maxMetadataBytes)
		}
		*used += cost
	}
	return nil
}
