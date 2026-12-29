package document

import (
	"bytes"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"novera/internal/bigfile/encodingx"
)

func trimLineEndingPrefix(data []byte, lineStart int, contentEnd int, encodingName string) int {
	switch encodingName {
	case "UTF-16LE":
		if contentEnd >= lineStart+2 && bytes.Equal(data[contentEnd-2:contentEnd], []byte{0x0D, 0x00}) {
			return contentEnd - 2
		}
	case "UTF-16BE":
		if contentEnd >= lineStart+2 && bytes.Equal(data[contentEnd-2:contentEnd], []byte{0x00, 0x0D}) {
			return contentEnd - 2
		}
	default:
		if contentEnd > lineStart && data[contentEnd-1] == '\r' {
			return contentEnd - 1
		}
	}
	return contentEnd
}

func decodeVisibleText(encodingName string, data []byte, atFileStart bool) string {
	text, _ := decodeVisibleTextWithOffsets(encodingName, data, atFileStart)
	return text
}

func alignVisibleDisplayEnd(data []byte, displayStart, proposedEnd int, absoluteBase int64, encodingName string) int {
	if proposedEnd <= displayStart || proposedEnd >= len(data) {
		return proposedEnd
	}
	switch encodingName {
	case "UTF-8", "":
		for proposedEnd > displayStart && proposedEnd < len(data) && !utf8.RuneStart(data[proposedEnd]) {
			proposedEnd--
		}
	case "UTF-16LE", "UTF-16BE":
		if (absoluteBase+int64(proposedEnd))&1 != 0 {
			proposedEnd--
		}
		if proposedEnd >= displayStart+2 && proposedEnd+2 <= len(data) {
			before := decodeUTF16Unit(data[proposedEnd-2:proposedEnd], encodingName)
			after := decodeUTF16Unit(data[proposedEnd:proposedEnd+2], encodingName)
			if before >= 0xD800 && before <= 0xDBFF && after >= 0xDC00 && after <= 0xDFFF {
				proposedEnd -= 2
			}
		}
	}
	return proposedEnd
}

func alignVisibleDisplayStart(data []byte, lineStart, proposedStart, contentEnd int, absoluteBase int64, encodingName string) int {
	if proposedStart <= lineStart || proposedStart >= contentEnd {
		return proposedStart
	}
	switch encodingName {
	case "UTF-8", "":
		for proposedStart < contentEnd && !utf8.RuneStart(data[proposedStart]) {
			proposedStart++
		}
	case "UTF-16LE", "UTF-16BE":
		if (absoluteBase+int64(proposedStart))&1 != 0 {
			proposedStart++
		}
		if proposedStart >= lineStart+2 && proposedStart+2 <= contentEnd {
			before := decodeUTF16Unit(data[proposedStart-2:proposedStart], encodingName)
			at := decodeUTF16Unit(data[proposedStart:proposedStart+2], encodingName)
			if before >= 0xD800 && before <= 0xDBFF && at >= 0xDC00 && at <= 0xDFFF {
				proposedStart += 2
			}
		}
	}
	if proposedStart > contentEnd {
		return contentEnd
	}
	return proposedStart
}

func decodeUTF16Unit(data []byte, encodingName string) uint16 {
	if len(data) < 2 {
		return 0
	}
	if encodingName == "UTF-16BE" {
		return uint16(data[0])<<8 | uint16(data[1])
	}
	return uint16(data[1])<<8 | uint16(data[0])
}

func decodeVisibleTextWithOffsets(encodingName string, data []byte, atFileStart bool) (string, []int) {
	bomLen := 0
	if atFileStart {
		switch encodingName {
		case "UTF-8":
			trimmed := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
			bomLen = len(data) - len(trimmed)
			data = trimmed
		case "UTF-16LE":
			trimmed := bytes.TrimPrefix(data, []byte{0xFF, 0xFE})
			bomLen = len(data) - len(trimmed)
			data = trimmed
		case "UTF-16BE":
			trimmed := bytes.TrimPrefix(data, []byte{0xFE, 0xFF})
			bomLen = len(data) - len(trimmed)
			data = trimmed
		}
	}
	switch encodingName {
	case "UTF-8":
		return decodeUTF8WithOffsets(data, bomLen)
	case "UTF-16LE":
		return decodeUTF16WithOffsets(data, bomLen, true)
	case "UTF-16BE":
		return decodeUTF16WithOffsets(data, bomLen, false)
	default:
		return decodeSingleByteWithOffsets(encodingName, data, bomLen)
	}
}

func decodeUTF8WithOffsets(data []byte, bomLen int) (string, []int) {
	if len(data) == 0 {
		return "", []int{bomLen}
	}
	var b strings.Builder
	offsets := make([]int, 0, len(data)+1)
	offsets = append(offsets, bomLen)
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			offsets = append(offsets, bomLen+i)
			continue
		}
		b.WriteRune(r)
		i += size
		offsets = append(offsets, bomLen+i)
	}
	return b.String(), offsets
}

func decodeUTF16WithOffsets(data []byte, bomLen int, littleEndian bool) (string, []int) {
	if len(data) == 0 {
		return "", []int{bomLen}
	}
	var b strings.Builder
	offsets := []int{bomLen}
	for i := 0; i+1 < len(data); {
		u := uint16(data[i]) | uint16(data[i+1])<<8
		if !littleEndian {
			u = uint16(data[i+1]) | uint16(data[i])<<8
		}
		width := 2
		r := rune(u)
		if utf16.IsSurrogate(r) {
			if i+3 < len(data) {
				v := uint16(data[i+2]) | uint16(data[i+3])<<8
				if !littleEndian {
					v = uint16(data[i+3]) | uint16(data[i+2])<<8
				}
				if decoded := utf16.DecodeRune(r, rune(v)); decoded != utf8.RuneError {
					r = decoded
					width = 4
				} else {
					r = utf8.RuneError
				}
			} else {
				r = utf8.RuneError
			}
		}
		b.WriteRune(r)
		i += width
		offsets = append(offsets, bomLen+i)
	}
	if len(data)%2 == 1 {
		b.WriteRune(utf8.RuneError)
		offsets = append(offsets, bomLen+len(data))
	}
	return b.String(), offsets
}

func decodeSingleByteWithOffsets(encodingName string, data []byte, bomLen int) (string, []int) {
	text := encodingx.DecodeBytesBestEffort(encodingName, data)
	offsets := make([]int, 0, len(data)+1)
	offsets = append(offsets, bomLen)
	for i := 1; i <= len(data); i++ {
		offsets = append(offsets, bomLen+i)
	}
	return text, offsets
}
