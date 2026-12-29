package workspace

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"unicode/utf8"

	"novera/internal/paths"
)

// maxChunkBytes caps a single large-file page so the read + bridge transfer
// stays bounded regardless of what the caller asks for.
const maxChunkBytes = 2 << 20 // 2 MiB

// FileChunk is one byte-range page of a file, for the read-only viewer that
// handles files too large for the editor. Text windows may expand by at most a
// few bytes to complete a rune/surrogate pair; the whole file is never read.
type FileChunk struct {
	Path     string `json:"path"`
	Offset   int64  `json:"offset"`   // actual decoder-aligned byte offset of this page
	Length   int    `json:"length"`   // source bytes actually returned/decoded
	Total    int64  `json:"total"`    // total file size in bytes
	EOF      bool   `json:"eof"`      // this page reaches the end of the file
	Binary   bool   `json:"binary"`   // the file looks binary (sniffed from its head)
	Encoding string `json:"encoding"` // detected source encoding; empty when binary
	Text     string `json:"text"`     // decoded UTF-8 text page (empty when Binary)
	Hex      string `json:"hex"`      // canonical hex dump (only when Binary)
}

// ReadFileRange returns one bounded, encoding-aware byte-range page using
// ReadAt, so a multi-GB file can be inspected without loading it whole. Source
// encoding is detected from the head; text boundaries are decoder-aligned and
// binary files retain exact requested offsets as a hex dump.
func (s *Service) ReadFileRange(rel string, offset int64, length int) (FileChunk, error) {
	root, generation := s.workspaceSnapshot()
	abs, err := paths.Resolve(root, rel)
	if err != nil {
		return FileChunk{}, err
	}
	if length <= 0 || length > maxChunkBytes {
		length = maxChunkBytes
	}
	// Check before opening to avoid blocking on a FIFO or device. Verify
	// the opened handle as well in case a path changed during acquisition.
	info, err := os.Stat(abs)
	if err != nil {
		return FileChunk{}, err
	}
	if !info.Mode().IsRegular() {
		return FileChunk{}, errors.New("range reads require a regular file")
	}
	f, err := os.Open(abs)
	if err != nil {
		return FileChunk{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return FileChunk{}, err
	}
	if !st.Mode().IsRegular() || !os.SameFile(info, st) {
		return FileChunk{}, errors.New("file changed while opening the requested range")
	}
	total := st.Size()
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}

	// Detect source encoding from the head, independent of the requested page.
	head := make([]byte, min(total, int64(binarySniffBytes)))
	if _, err := f.ReadAt(head, 0); err != nil {
		return FileChunk{}, err
	}
	encoding, binary := detectPageEncoding(head, int64(len(head)) == total)

	readOffset := offset
	readEnd := total
	if total-offset > int64(length) {
		readEnd = offset + int64(length)
	}
	if !binary && offset < total {
		switch encoding {
		case encUTF8, encUTF8BOM:
			readOffset, readEnd, err = alignUTF8Page(f, readOffset, readEnd, total, encoding == encUTF8BOM)
		case encUTF16LE, encUTF16BE:
			readOffset, readEnd, err = alignUTF16Page(f, readOffset, readEnd, total, encoding)
		}
		if err != nil {
			return FileChunk{}, err
		}
	}

	readLength := readEnd - readOffset
	if readLength < 0 || readLength > int64(maxChunkBytes+8) {
		return FileChunk{}, errors.New("decoder-aligned page exceeds the bounded overlap allowance")
	}
	buf := make([]byte, int(readLength))
	n, readErr := f.ReadAt(buf, readOffset)
	if readErr != nil && readErr != io.EOF {
		return FileChunk{}, readErr
	}
	buf = buf[:n]

	out := FileChunk{
		Path:     rel,
		Offset:   readOffset,
		Length:   n,
		Total:    total,
		EOF:      readOffset+int64(n) >= total,
		Binary:   binary,
		Encoding: encoding,
	}
	if binary {
		out.Hex = hex.Dump(buf)
	} else {
		out.Text, err = decodeTextPage(buf, encoding, readOffset)
		if err != nil {
			return FileChunk{}, err
		}
	}
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return FileChunk{}, err
	}
	return out, nil
}

func alignUTF8Page(f *os.File, start, end, total int64, hasBOM bool) (int64, int64, error) {
	base := int64(0)
	if hasBOM {
		base = int64(len(bomUTF8))
		if start < base {
			start = 0
		}
	}
	for skipped := 0; start > base; skipped++ {
		b, err := readByteAt(f, start)
		if err != nil {
			return 0, 0, err
		}
		if b&0xC0 != 0x80 {
			break
		}
		if skipped >= utf8.UTFMax-1 {
			return 0, 0, errors.New("invalid UTF-8 at page start")
		}
		start--
	}
	for skipped := 0; end < total; skipped++ {
		b, err := readByteAt(f, end)
		if err != nil {
			return 0, 0, err
		}
		if b&0xC0 != 0x80 {
			break
		}
		if skipped >= utf8.UTFMax-1 {
			return 0, 0, errors.New("invalid UTF-8 at page end")
		}
		end++
	}
	return start, end, nil
}

func alignUTF16Page(f *os.File, start, end, total int64, encoding string) (int64, int64, error) {
	base := int64(0)
	if total >= 2 {
		var prefix [2]byte
		if _, err := f.ReadAt(prefix[:], 0); err != nil {
			return 0, 0, err
		}
		if encoding == encUTF16LE && bytes.Equal(prefix[:], bomUTF16LE) ||
			encoding == encUTF16BE && bytes.Equal(prefix[:], bomUTF16BE) {
			base = 2
		}
	}
	if start < base {
		start = 0
	} else {
		start = base + (start-base)/2*2
	}
	if end < base {
		end = base
	} else if (end-base)%2 != 0 {
		end++
	}
	if end > total {
		end = total
	}
	bigEndian := encoding == encUTF16BE
	if start >= base+2 && start+2 <= total {
		u, err := readUTF16UnitAt(f, start, bigEndian)
		if err != nil {
			return 0, 0, err
		}
		if u >= 0xDC00 && u <= 0xDFFF {
			start -= 2
		}
	}
	if end >= base+2 && end < total {
		u, err := readUTF16UnitAt(f, end-2, bigEndian)
		if err != nil {
			return 0, 0, err
		}
		if u >= 0xD800 && u <= 0xDBFF && end+2 <= total {
			end += 2
		}
	}
	return start, end, nil
}

func readByteAt(f *os.File, offset int64) (byte, error) {
	var b [1]byte
	if _, err := f.ReadAt(b[:], offset); err != nil {
		return 0, err
	}
	return b[0], nil
}

func readUTF16UnitAt(f *os.File, offset int64, bigEndian bool) (uint16, error) {
	var b [2]byte
	if _, err := f.ReadAt(b[:], offset); err != nil {
		return 0, err
	}
	if bigEndian {
		return uint16(b[0])<<8 | uint16(b[1]), nil
	}
	return uint16(b[1])<<8 | uint16(b[0]), nil
}
