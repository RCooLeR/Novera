package workspace

import (
	"bytes"
	"errors"
	"fmt"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// ReadFileWithEncoding reopens a byte-preserving fallback without writing.
// It has the same path, size and workspace checks as ReadFile.
func (s *Service) ReadFileWithEncoding(rel, selected string) (FileContent, error) {
	if legacyCodec(selected) == nil {
		return FileContent{}, errors.New("choose a supported source encoding")
	}
	return s.readFile(rel, selected)
}

// The existing latin-1 wire label identifies the automatic fallback.
// Explicit ISO-8859-1 is a confirmed choice, even when the text is identical.
func legacyCodec(name string) encoding.Encoding {
	switch name {
	case "iso-8859-1":
		return charmap.ISO8859_1
	case "windows-1250":
		return charmap.Windows1250
	case "windows-1251":
		return charmap.Windows1251
	case "windows-1252":
		return charmap.Windows1252
	case "shift-jis":
		return japanese.ShiftJIS
	case "gbk":
		return simplifiedchinese.GBK
	default:
		return nil
	}
}

func decodeLegacyText(data []byte, name string) (string, error) {
	codec := legacyCodec(name)
	if codec == nil {
		return "", errors.New("unsupported source encoding")
	}
	decoded, err := codec.NewDecoder().Bytes(data)
	if err == nil {
		original, err := codec.NewEncoder().Bytes(decoded)
		if err == nil && bytes.Equal(data, original) {
			return string(decoded), nil
		}
	}
	return "", fmt.Errorf("cannot read this file as %s without losing bytes. Try another encoding", name)
}

func encodeLegacyText(content, name string, codec encoding.Encoding) ([]byte, error) {
	data, err := codec.NewEncoder().Bytes([]byte(content))
	if err == nil {
		decoded, err := codec.NewDecoder().Bytes(data)
		if err == nil && string(decoded) == content {
			return data, nil
		}
	}
	return nil, fmt.Errorf("the edited text cannot be represented exactly in %s", name)
}
