package replace

import (
	"bytes"
	"fmt"
	"strconv"
)

type phpSerializedRewriter struct {
	input           []byte
	pos             int
	find            []byte
	replacement     []byte
	caseInsensitive bool
	wholeWord       bool
	matches         int
	nodes           int
	nestedBytes     int
}

func (parser *phpSerializedRewriter) parseValue(depth int, key bool) ([]byte, error) {
	if depth > maxPHPSerializedDepth || parser.nodes >= maxPHPSerializedNodes || parser.pos >= len(parser.input) {
		return nil, ErrUnsupportedPHPSerializedData
	}
	parser.nodes++
	if key && parser.input[parser.pos] != 's' && parser.input[parser.pos] != 'i' {
		return nil, ErrUnsupportedPHPSerializedData
	}
	switch parser.input[parser.pos] {
	case 'N':
		return parser.copyNull()
	case 'b', 'i', 'd', 'r', 'R':
		return parser.copyScalar()
	case 's', 'E':
		return parser.parseByteString(depth, key)
	case 'S':
		// Upper-case S uses escaped-byte semantics that cannot be treated as a
		// raw byte string without a dedicated decoder.
		return nil, ErrUnsupportedPHPSerializedData
	case 'a':
		return parser.parseArray(depth)
	case 'O':
		return parser.parseObject(depth)
	case 'C':
		// Serializable::serialize payloads are opaque application-defined data.
		return nil, ErrUnsupportedPHPSerializedData
	default:
		return nil, ErrUnsupportedPHPSerializedData
	}
}

func (parser *phpSerializedRewriter) copyNull() ([]byte, error) {
	if len(parser.input)-parser.pos < 2 || parser.input[parser.pos] != 'N' || parser.input[parser.pos+1] != ';' {
		return nil, ErrUnsupportedPHPSerializedData
	}
	parser.pos += 2
	return []byte{'N', ';'}, nil
}

func (parser *phpSerializedRewriter) copyScalar() ([]byte, error) {
	start := parser.pos
	kind := parser.input[parser.pos]
	if len(parser.input)-parser.pos < 3 || parser.input[parser.pos+1] != ':' {
		return nil, ErrUnsupportedPHPSerializedData
	}
	parser.pos += 2
	valueStart := parser.pos
	for parser.pos < len(parser.input) && parser.input[parser.pos] != ';' {
		parser.pos++
	}
	if parser.pos >= len(parser.input) || parser.pos == valueStart {
		return nil, ErrUnsupportedPHPSerializedData
	}
	value := parser.input[valueStart:parser.pos]
	if !validPHPSerializedScalar(kind, value) {
		return nil, ErrUnsupportedPHPSerializedData
	}
	parser.pos++
	return append([]byte(nil), parser.input[start:parser.pos]...), nil
}

func validPHPSerializedScalar(kind byte, value []byte) bool {
	switch kind {
	case 'b':
		return bytes.Equal(value, []byte{'0'}) || bytes.Equal(value, []byte{'1'})
	case 'i', 'r', 'R':
		start := 0
		if kind == 'i' && len(value) > 1 && (value[0] == '-' || value[0] == '+') {
			start = 1
		}
		if start == len(value) {
			return false
		}
		for _, b := range value[start:] {
			if !isASCIIDigit(b) {
				return false
			}
		}
		return true
	case 'd':
		_, err := strconv.ParseFloat(string(value), 64)
		return err == nil || bytes.Equal(value, []byte("NAN")) || bytes.Equal(value, []byte("INF")) || bytes.Equal(value, []byte("-INF"))
	default:
		return false
	}
}

func (parser *phpSerializedRewriter) parseByteString(depth int, key bool) ([]byte, error) {
	start := parser.pos
	kind := parser.input[start]
	parser.pos++
	length, err := parser.readLengthColon()
	if err != nil || !parser.consume('"') || length < 0 {
		return nil, ErrUnsupportedPHPSerializedData
	}
	if len(parser.input)-parser.pos < 2 || length > len(parser.input)-parser.pos-2 {
		return nil, fmt.Errorf("declared string length exceeds remaining bytes: %w", ErrUnsupportedPHPSerializedData)
	}
	value := parser.input[parser.pos : parser.pos+length]
	parser.pos += length
	if !parser.consume('"') || !parser.consume(';') {
		return nil, fmt.Errorf("declared string length does not match closing delimiter: %w", ErrUnsupportedPHPSerializedData)
	}
	// Keys, property names and enum identities are structural metadata.
	// Replacing them can silently collapse different keys into one.
	if key || kind == 'E' {
		return parser.input[start:parser.pos], nil
	}
	opts := BatchOptions{
		CaseInsensitive: parser.caseInsensitive,
		WholeWord:       parser.wholeWord,
	}
	if !hasSQLPlainMatch(value, parser.find, opts) {
		return parser.input[start:parser.pos], nil
	}
	var next []byte
	if containsPHPSerialization(value) {
		// WordPress may serialize an already serialized string. Descend
		// with shared depth, node and cumulative byte budgets. Never guess
		// a terminator or rewrite malformed nested data as plain text.
		if len(value) > MaxSQLSerializedLiteralBytes-parser.nestedBytes {
			return nil, fmt.Errorf("nested serialized payload: %w", ErrSQLReplaceResourceLimit)
		}
		parser.nestedBytes += len(value)
		input, pos := parser.input, parser.pos
		parser.input, parser.pos = value, 0
		next, err = parser.parseValue(depth+1, false)
		end := parser.pos
		parser.input, parser.pos = input, pos
		if err != nil {
			return nil, fmt.Errorf("nested serialized payload: %w", err)
		}
		if end != len(value) {
			return nil, fmt.Errorf("trailing bytes in nested serialized payload: %w", ErrUnsupportedPHPSerializedData)
		}
	} else {
		if encodedPHPSerializationHazard(value, parser.find, opts) {
			return nil, fmt.Errorf("encoded serialized payload: %w", ErrUnsupportedPHPSerializedData)
		}
		var count int
		next, count, err = replaceBytesBounded(value, parser.find, parser.replacement, opts)
		if err != nil {
			return nil, err
		}
		parser.matches += count
	}
	out := []byte{kind, ':'}
	out = strconv.AppendInt(out, int64(len(next)), 10)
	out = append(out, ':', '"')
	out = append(out, next...)
	out = append(out, '"', ';')
	return out, nil
}

func (parser *phpSerializedRewriter) parseArray(depth int) ([]byte, error) {
	parser.pos++
	count, err := parser.readLengthColon()
	if err != nil || !parser.consume('{') || count < 0 || count > maxPHPSerializedNodes/2 {
		return nil, ErrUnsupportedPHPSerializedData
	}
	valueCount := count * 2
	if valueCount > maxPHPSerializedNodes-parser.nodes || valueCount > (len(parser.input)-parser.pos)/2 {
		return nil, ErrUnsupportedPHPSerializedData
	}
	out := []byte{'a', ':'}
	out = strconv.AppendInt(out, int64(count), 10)
	out = append(out, ':', '{')
	for index := 0; index < valueCount; index++ {
		value, valueErr := parser.parseValue(depth+1, index%2 == 0)
		if valueErr != nil {
			return nil, valueErr
		}
		if len(out) > MaxSQLSerializedOutputLiteralBytes-len(value) {
			return nil, fmt.Errorf("%w: rewritten serialized value exceeds %d bytes", ErrSQLReplaceResourceLimit, MaxSQLSerializedOutputLiteralBytes)
		}
		out = append(out, value...)
	}
	if !parser.consume('}') {
		return nil, ErrUnsupportedPHPSerializedData
	}
	out = append(out, '}')
	return out, nil
}

func (parser *phpSerializedRewriter) parseObject(depth int) ([]byte, error) {
	parser.pos++
	class, err := parser.readLengthDelimitedBytes()
	if err != nil {
		return nil, err
	}
	properties, err := parser.readLengthColon()
	if err != nil || !parser.consume('{') || properties < 0 || properties > maxPHPSerializedNodes/2 {
		return nil, ErrUnsupportedPHPSerializedData
	}
	valueCount := properties * 2
	if valueCount > maxPHPSerializedNodes-parser.nodes || valueCount > (len(parser.input)-parser.pos)/2 {
		return nil, ErrUnsupportedPHPSerializedData
	}
	out := []byte{'O', ':'}
	out = strconv.AppendInt(out, int64(len(class)), 10)
	out = append(out, ':', '"')
	out = append(out, class...)
	out = append(out, '"', ':')
	out = strconv.AppendInt(out, int64(properties), 10)
	out = append(out, ':', '{')
	for index := 0; index < valueCount; index++ {
		value, valueErr := parser.parseValue(depth+1, index%2 == 0)
		if valueErr != nil {
			return nil, valueErr
		}
		if len(out) > MaxSQLSerializedOutputLiteralBytes-len(value) {
			return nil, fmt.Errorf("%w: rewritten serialized value exceeds %d bytes", ErrSQLReplaceResourceLimit, MaxSQLSerializedOutputLiteralBytes)
		}
		out = append(out, value...)
	}
	if !parser.consume('}') {
		return nil, ErrUnsupportedPHPSerializedData
	}
	out = append(out, '}')
	return out, nil
}

func (parser *phpSerializedRewriter) readLengthDelimitedBytes() ([]byte, error) {
	length, err := parser.readLengthColon()
	if err != nil || !parser.consume('"') || length < 0 {
		return nil, ErrUnsupportedPHPSerializedData
	}
	if len(parser.input)-parser.pos < 2 || length > len(parser.input)-parser.pos-2 {
		return nil, ErrUnsupportedPHPSerializedData
	}
	value := parser.input[parser.pos : parser.pos+length]
	parser.pos += length
	// readLengthColon owns the separator before the property count.
	if !parser.consume('"') {
		return nil, ErrUnsupportedPHPSerializedData
	}
	return value, nil
}

func (parser *phpSerializedRewriter) readLengthColon() (int, error) {
	if !parser.consume(':') {
		return 0, ErrUnsupportedPHPSerializedData
	}
	start := parser.pos
	value := 0
	for parser.pos < len(parser.input) && isASCIIDigit(parser.input[parser.pos]) {
		digit := int(parser.input[parser.pos] - '0')
		if value > (int(^uint(0)>>1)-digit)/10 {
			return 0, ErrUnsupportedPHPSerializedData
		}
		value = value*10 + digit
		parser.pos++
	}
	if start == parser.pos || !parser.consume(':') {
		return 0, ErrUnsupportedPHPSerializedData
	}
	return value, nil
}

func (parser *phpSerializedRewriter) consume(want byte) bool {
	if parser.pos >= len(parser.input) || parser.input[parser.pos] != want {
		return false
	}
	parser.pos++
	return true
}
