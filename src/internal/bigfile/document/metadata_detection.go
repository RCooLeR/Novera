package document

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"

	"novera/internal/bigfile/encodingx"
	"novera/internal/bigfile/plugins/filetype"
)

func detectMetadata(path string, size int64, sample []byte) Metadata {
	truncatedSample := int64(len(sample)) < size
	var enc encodingx.Info
	if truncatedSample {
		enc = encodingx.DetectPrefixSample(sample)
	} else {
		enc = encodingx.DetectSample(sample)
	}
	binary, binaryConfidence := detectBinary(sample, truncatedSample)
	var override string
	if recovered, ok := encodingx.RecoverViewerEncoding(sample, enc, truncatedSample, binary); ok {
		enc = recovered
		override = enc.Name
	}
	if enc.RequiresConfirmation || strings.HasPrefix(enc.Name, "UTF-16") || strings.HasPrefix(enc.Name, "UTF-32") {
		binary = false
		binaryConfidence = enc.Confidence
	}
	decodedSample := ""
	if !enc.RequiresConfirmation {
		decodedSample = encodingx.DecodeBytesBestEffort(enc.Name, sample)
	}

	return Metadata{
		automaticViewerFallback:      override != "",
		EncodingOverride:             override,
		Path:                         path,
		Size:                         size,
		Encoding:                     enc.Name,
		EncodingConfidence:           enc.Confidence,
		EncodingRequiresConfirmation: enc.RequiresConfirmation,
		HasBOM:                       enc.HasBOM,
		LineEnding:                   sampleLineEnding(decodedSample, truncatedSample),
		FileType:                     detectFileType(path, decodedSample, binary),
		Binary:                       binary,
		BinaryConfidence:             binaryConfidence,
	}
}

// PersistentViewerEncoding carries only a user's explicit choice through
// refresh. A newly readable sample should restore automatic detection.
func (meta Metadata) PersistentViewerEncoding() string {
	if meta.automaticViewerFallback {
		return ""
	}
	return meta.EncodingOverride
}

// ValidateViewerEncoding rejects incompatible choices before disturbing the
// current generation. Empty means restore automatic detection.
func (meta Metadata) ValidateViewerEncoding(encoding string) error {
	if encoding == "" {
		return nil
	}
	if meta.Binary {
		return errors.New("binary data cannot be reinterpreted as text. Use hex view")
	}
	if meta.HasBOM && meta.Encoding != encoding {
		return errors.New("the encoding conflicts with the byte order mark. Use automatic detection")
	}
	switch encoding {
	case "UTF-8", "Windows-1251", "Windows-1252":
	case "UTF-16LE", "UTF-16BE":
		if meta.Size%2 != 0 {
			return errors.New("UTF-16 requires complete two-byte units. Choose another encoding")
		}
	default:
		return errors.New("unsupported viewer encoding. Choose UTF-8, UTF-16LE, UTF-16BE, Windows-1251 or Windows-1252")
	}
	return nil
}

// applyViewerEncoding leaves confidence tied to automatic detection. It
// changes only the interpretation of a fresh document, never the source bytes.
func applyViewerEncoding(meta *Metadata, encoding string, sample []byte) error {
	if err := meta.ValidateViewerEncoding(encoding); err != nil {
		return err
	}
	if !strings.HasPrefix(encoding, "UTF-16") && bytes.IndexByte(sample, 0) >= 0 {
		return errors.New("the file contains NUL bytes. Use UTF-16 or hex view")
	}
	decoded := encodingx.DecodeBytesBestEffort(encoding, sample)
	meta.EncodingOverride = encoding
	meta.automaticViewerFallback = false
	meta.Encoding = encoding
	meta.EncodingRequiresConfirmation = false
	meta.LineEnding = sampleLineEnding(decoded, int64(len(sample)) < meta.Size)
	meta.FileType = detectFileType(meta.Path, decoded, false)
	return nil
}

func detectBinary(sample []byte, allowIncompleteUTF8Tail bool) (bool, float64) {
	if len(sample) == 0 {
		return false, 0
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true, 0.95
	}
	if utf8.Valid(sample) || (allowIncompleteUTF8Tail && encodingx.ValidUTF8Prefix(sample)) {
		return false, 0.8
	}

	control := 0
	for _, b := range sample {
		if b < 0x09 || (b > 0x0D && b < 0x20) {
			control++
		}
	}
	ratio := float64(control) / float64(len(sample))
	if ratio > 0.03 {
		return true, ratio
	}
	return false, 0.5
}

func sampleLineEnding(sample string, truncated bool) string {
	// A final CR may be the first half of a CRLF outside the sample.
	if truncated {
		sample = strings.TrimSuffix(sample, "\r")
	}
	return detectLineEnding(sample)
}

func detectLineEnding(sample string) string {
	if len(sample) == 0 {
		return "unknown"
	}

	crlf := strings.Count(sample, "\r\n")
	lf := strings.Count(sample, "\n") - crlf
	cr := strings.Count(sample, "\r") - crlf

	types := 0
	if crlf > 0 {
		types++
	}
	if lf > 0 {
		types++
	}
	if cr > 0 {
		types++
	}
	if types > 1 {
		return "mixed"
	}
	switch {
	case crlf > 0:
		return "CRLF"
	case lf > 0:
		return "LF"
	case cr > 0:
		return "CR"
	default:
		return "none"
	}
}

func detectFileType(path string, sample string, binary bool) string {
	return filetype.Detect(path, sample, binary)
}
