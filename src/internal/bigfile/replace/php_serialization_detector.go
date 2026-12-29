package replace

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

func encodedPHPSerializationHazard(value []byte, find []byte, opts BatchOptions) bool {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) < 8 {
		return false
	}
	if decoded, ok := decodeLikelyHex(trimmed); ok && containsPHPSerialization(decoded) {
		return true
	}
	if decoded, ok := decodeLikelyBase64(trimmed); ok && containsPHPSerialization(decoded) {
		return true
	}
	return false
}

func decodeLikelyHex(value []byte) ([]byte, bool) {
	text := string(value)
	if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
		text = text[2:]
	}
	if len(text) < 8 || len(text)%2 != 0 {
		return nil, false
	}
	for _, char := range text {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
			return nil, false
		}
	}
	decoded, err := hex.DecodeString(text)
	return decoded, err == nil
}

func decodeLikelyBase64(value []byte) ([]byte, bool) {
	text := string(value)
	if len(text) < 12 || len(text)%4 != 0 {
		return nil, false
	}
	for _, char := range text {
		if !((char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') ||
			(char >= '0' && char <= '9') || char == '+' || char == '/' || char == '=') {
			return nil, false
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(text)
	return decoded, err == nil
}

type phpSerializationScanState uint8

const (
	phpSerializationIdle phpSerializationScanState = iota
	phpSerializationWantColon
	phpSerializationWantDigit
	phpSerializationDigits
	phpSerializationWantValueStart
	phpSerializationEscapedQuote
)

// phpSerializationDetector recognizes high-confidence native PHP
// serialization prefixes in constant memory, including across scan chunks.
type phpSerializationDetector struct {
	state      phpSerializationScanState
	kind       byte
	nextOffset int64
	detected   bool
}

func (detector *phpSerializationDetector) Inspect(data []byte) {
	if detector.detected {
		detector.nextOffset += int64(len(data))
		return
	}
	for index, b := range data {
		detector.inspectByte(b, detector.nextOffset+int64(index))
		if detector.detected {
			break
		}
	}
	detector.nextOffset += int64(len(data))
}

func (detector *phpSerializationDetector) inspectByte(b byte, offset int64) {
	switch detector.state {
	case phpSerializationIdle:
		detector.restartAt(b)
	case phpSerializationWantColon:
		if b == ':' {
			detector.state = phpSerializationWantDigit
			return
		}
		detector.restartAt(b)
	case phpSerializationWantDigit:
		if isASCIIDigit(b) {
			detector.state = phpSerializationDigits
			return
		}
		detector.restartAt(b)
	case phpSerializationDigits:
		if isASCIIDigit(b) {
			return
		}
		if b == ':' {
			detector.state = phpSerializationWantValueStart
			return
		}
		detector.restartAt(b)
	case phpSerializationWantValueStart:
		if detector.kind == 'a' {
			if b == '{' {
				detector.detected = true
				return
			}
			detector.restartAt(b)
			return
		}
		if b == '"' {
			detector.detected = true
			return
		}
		if b == '\\' {
			detector.state = phpSerializationEscapedQuote
			return
		}
		detector.restartAt(b)
	case phpSerializationEscapedQuote:
		if b == '\\' {
			return
		}
		if b == '"' {
			detector.detected = true
			return
		}
		detector.restartAt(b)
	default:
		detector.state = phpSerializationIdle
		detector.restartAt(b)
	}
	_ = offset
}

func (detector *phpSerializationDetector) restartAt(b byte) {
	if isPHPSerializationLengthKind(b) {
		detector.kind = b
		detector.state = phpSerializationWantColon
		return
	}
	detector.kind = 0
	detector.state = phpSerializationIdle
}

func containsPHPSerialization(value []byte) bool {
	var detector phpSerializationDetector
	detector.Inspect(value)
	return detector.detected
}

func isPHPSerializationLengthKind(b byte) bool {
	switch b {
	case 'a', 's', 'S', 'O', 'C', 'E':
		return true
	default:
		return false
	}
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}
