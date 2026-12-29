package replace

import (
	"fmt"

	"novera/internal/bigfile/asciifold"
)

func replaceSQLLiteralDecoded(value []byte, find []byte, replacement []byte, opts BatchOptions) ([]byte, int, error) {
	if !hasSQLPlainMatch(value, find, opts) {
		return value, 0, nil
	}
	if !containsPHPSerialization(value) {
		if encodedPHPSerializationHazard(value, find, opts) {
			return nil, 0, fmt.Errorf("encoded serialized payload: %w", ErrUnsupportedPHPSerializedData)
		}
		return replaceBytesBounded(value, find, replacement, opts)
	}
	parser := phpSerializedRewriter{
		input:           value,
		find:            find,
		replacement:     replacement,
		caseInsensitive: opts.CaseInsensitive,
		wholeWord:       opts.WholeWord,
	}
	out, err := parser.parseValue(0, false)
	if err != nil {
		return nil, 0, fmt.Errorf("serialized payload near decoded byte %d: %w", parser.pos, err)
	}
	if parser.pos != len(value) {
		return nil, 0, fmt.Errorf("extra data after serialized payload at decoded byte %d: %w", parser.pos, ErrUnsupportedPHPSerializedData)
	}
	return out, parser.matches, nil
}

func hasSQLPlainMatch(value []byte, find []byte, opts BatchOptions) bool {
	needle := find
	if opts.CaseInsensitive {
		needle = asciifold.Fold(find)
	}
	searchPos := 0
	for searchPos < len(value) {
		index := indexPlain(value[searchPos:], needle, opts.CaseInsensitive)
		if index < 0 {
			return false
		}
		start := searchPos + index
		if replaceWordBoundaryOK(value, start, len(find), 0, int64(len(value)), opts.WholeWord) {
			return true
		}
		searchPos = start + 1
	}
	return false
}

// Count before allocating. Dense matches must not retain one integer per byte.
func literalMatches(value []byte, needle []byte, opts BatchOptions, visit func(int)) int {
	count := 0
	for searchPos := 0; searchPos < len(value) && len(needle) > 0; {
		index := indexPlain(value[searchPos:], needle, opts.CaseInsensitive)
		if index < 0 {
			break
		}
		start := searchPos + index
		if replaceWordBoundaryOK(value, start, len(needle), 0, int64(len(value)), opts.WholeWord) {
			if visit != nil {
				visit(start)
			}
			count++
			searchPos = start + len(needle)
		} else {
			searchPos = start + 1
		}
	}
	return count
}

func replaceBytesBounded(value []byte, find []byte, replacement []byte, opts BatchOptions) ([]byte, int, error) {
	needle := find
	if opts.CaseInsensitive {
		needle = asciifold.Fold(find)
	}
	matches := literalMatches(value, needle, opts, nil)
	if matches == 0 {
		return value, 0, nil
	}
	outputLength := int64(len(value))
	delta := int64(len(replacement)) - int64(len(find))
	if delta > 0 {
		count := int64(matches)
		limit := int64(MaxSQLSerializedOutputLiteralBytes)
		if outputLength > limit || count > (limit-outputLength)/delta {
			return nil, 0, fmt.Errorf("%w: rewritten SQL literal exceeds %d bytes", ErrSQLReplaceResourceLimit, MaxSQLSerializedOutputLiteralBytes)
		}
		outputLength += count * delta
	} else {
		outputLength += int64(matches) * delta
	}
	if outputLength < 0 || outputLength > int64(MaxSQLSerializedOutputLiteralBytes) {
		return nil, 0, fmt.Errorf("%w: invalid rewritten SQL literal size", ErrSQLReplaceResourceLimit)
	}
	out := make([]byte, 0, int(outputLength))
	writePos := 0
	literalMatches(value, needle, opts, func(start int) {
		out = append(out, value[writePos:start]...)
		out = append(out, replacement...)
		writePos = start + len(find)
	})
	out = append(out, value[writePos:]...)
	return out, matches, nil
}
