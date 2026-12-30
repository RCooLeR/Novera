package encodingx

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// RecoverViewerEncoding is only for display and search. The caller must
// keep automatic recovery separate from strict transform eligibility.
func RecoverViewerEncoding(sample []byte, detected Info, truncated, binary bool) (Info, bool) {
	if detected.HasBOM {
		return Info{}, false
	}
	if binary {
		if detected.RequiresConfirmation || strings.HasPrefix(detected.Name, "UTF-16") || bytes.IndexByte(sample, 0) < 0 {
			return Info{}, false
		}
		info, ok := scoreByteOrders(sample, truncated, true)
		return info, ok && !info.RequiresConfirmation
	}
	// Multibyte UTF-8 can also look like printable UTF-16 when a single
	// malformed byte rules out strict UTF-8 detection.
	if detected.Name == "UTF-8" || utf8.Valid(sample) || truncated && ValidUTF8Prefix(sample) {
		return Info{}, false
	}
	// A few valid pairs in a legacy code page are weak evidence. Require
	// at least 32 complete multibyte characters per malformed byte.
	var valid, bad int
	for len(sample) > 0 {
		if sample[0] < utf8.RuneSelf {
			sample = sample[1:]
			continue
		}
		_, width := utf8.DecodeRune(sample)
		if width == 1 {
			bad++
		} else {
			valid++
		}
		sample = sample[width:]
	}
	if bad == 0 || valid/32 < bad {
		return Info{}, false
	}
	return Info{Name: "UTF-8", Confidence: 0.65}, true
}
