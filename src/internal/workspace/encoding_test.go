package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestDecodeText(t *testing.T) {
	utf16le := func(s string) []byte {
		b, _ := encodeText(s, encUTF16LE)
		return b
	}
	utf16be := func(s string) []byte {
		b, _ := encodeText(s, encUTF16BE)
		return b
	}
	cases := []struct {
		name    string
		data    []byte
		wantTxt string
		wantEnc string
		wantOK  bool
	}{
		{"plain utf8", []byte("hello, мир"), "hello, мир", encUTF8, true},
		{"utf8 bom", append([]byte{0xEF, 0xBB, 0xBF}, []byte("café")...), "café", encUTF8BOM, true},
		{"utf16le bom", utf16le("Привет"), "Привет", encUTF16LE, true},
		{"utf16be bom", utf16be("Привет"), "Привет", encUTF16BE, true},
		{"latin1", []byte{'c', 'a', 'f', 0xE9}, "café", encLatin1, true}, // 0xE9 = é in latin-1
		{"binary", []byte{0x00, 0x01, 0x02, 'A', 'B', 0x00, 0x03}, "", "", false},
		{"bomless utf16le ascii", []byte{'h', 0, 'i', 0, '!', 0, '\n', 0}, "hi!\n", encUTF16LE, true},
	}
	for _, c := range cases {
		txt, enc, ok := decodeText(c.data)
		if ok != c.wantOK || (ok && (txt != c.wantTxt || enc != c.wantEnc)) {
			t.Errorf("%s: decodeText = (%q, %q, %v), want (%q, %q, %v)", c.name, txt, enc, ok, c.wantTxt, c.wantEnc, c.wantOK)
		}
	}
}

func TestUTF16SavePreservesOriginalBOMChoice(t *testing.T) {
	for _, enc := range []string{encUTF16LE, encUTF16BE} {
		for _, withBOM := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_bom_%v", enc, withBOM), func(t *testing.T) {
				original, err := encodeText("hello world 😀\n", enc)
				if err != nil {
					t.Fatal(err)
				}
				if !withBOM {
					original = original[2:]
				}
				root := t.TempDir()
				path := filepath.Join(root, "text.txt")
				if err := os.WriteFile(path, original, 0o600); err != nil {
					t.Fatal(err)
				}
				s := New()
				if _, err := s.Open(root); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(s.Close)
				read, err := s.ReadFile("text.txt")
				if err != nil || read.Binary || read.Encoding != enc || read.Content != "hello world 😀\n" {
					t.Fatalf("read = %+v error=%v", read, err)
				}
				// An unchanged editor save must preserve every source byte.
				result, err := s.WriteFile("text.txt", read.Content, read.Revision, read.Encoding)
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(got, original) {
					t.Fatal("unchanged UTF-16 save changed source bytes")
				}
				const edited = "hello earth 🚀\n"
				want, err := encodeText(edited, enc)
				if err != nil {
					t.Fatal(err)
				}
				if !withBOM {
					want = want[2:]
				}
				// Agent callers use the same original snapshot and representation.
				agentBytes, err := EncodeFileTextPreserving(edited, enc, original)
				if err != nil || !bytes.Equal(agentBytes, want) {
					t.Fatal("reviewed text encoder did not preserve the original BOM choice")
				}
				if _, err := s.WriteFile("text.txt", edited, result.Revision, enc); err != nil {
					t.Fatal(err)
				}
				got, err = os.ReadFile(path)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatal("edited UTF-16 save changed its BOM choice")
				}
				if _, err := s.WriteFile("text.txt", "stale", read.Revision, enc); !errors.Is(err, ErrStale) {
					t.Fatalf("stale save error = %v", err)
				}
			})
		}
	}
}

func TestUTF16DecodingRejectsUnpairedSurrogatesAndNUL(t *testing.T) {
	for _, enc := range []string{encUTF16LE, encUTF16BE} {
		for _, units := range [][]uint16{{0xD800}, {0xDC00}, {0xD800, 'a'}, {'a', 0xDC00}, {'a', 0, 'b'}} {
			t.Run(fmt.Sprintf("%s_%x", enc, units), func(t *testing.T) {
				prefix := bomUTF16LE
				if enc == encUTF16BE {
					prefix = bomUTF16BE
				}
				raw := append([]byte(nil), prefix...)
				for _, unit := range units {
					if enc == encUTF16BE {
						raw = append(raw, byte(unit>>8), byte(unit))
					} else {
						raw = append(raw, byte(unit), byte(unit>>8))
					}
				}
				if text, _, ok := decodeText(raw); ok || text != "" {
					t.Fatal("invalid UTF-16 was offered as editable text")
				}
				if _, err := decodeTextPage(raw, enc, 0); err == nil {
					t.Fatal("invalid UTF-16 page was silently replaced")
				}
				if _, err := EncodeFileTextPreserving("replacement", enc, raw); err == nil {
					t.Fatal("invalid original UTF-16 was accepted for a preserving write")
				}
				root := t.TempDir()
				path := filepath.Join(root, "invalid.txt")
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				s := New()
				if _, err := s.Open(root); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(s.Close)
				file, err := s.ReadFile("invalid.txt")
				if err != nil || !file.Binary || file.Content != "" {
					t.Fatalf("invalid UTF-16 file = %+v error=%v", file, err)
				}
				got, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(got, raw) {
					t.Fatal("inspection changed malformed source bytes")
				}
			})
		}
		// A literal replacement character and a valid surrogate pair are valid
		// source values; validation must distinguish them from decoder recovery.
		valid, err := encodeText("valid � 😀", enc)
		if err != nil {
			t.Fatal(err)
		}
		if text, _, ok := decodeText(valid); !ok || text != "valid � 😀" {
			t.Fatal("valid UTF-16 was refused")
		}
	}
	for _, enc := range []string{encUTF8, encUTF8BOM, encUTF16LE, encUTF16BE, encLatin1} {
		if _, err := encodeText(string([]byte{0xff}), enc); err == nil {
			t.Fatalf("invalid UTF-8 content accepted for %s", enc)
		}
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	for _, enc := range []string{encUTF8, encUTF8BOM, encUTF16LE, encUTF16BE, encLatin1} {
		src := "abc"
		if enc != encLatin1 {
			src = "abc — Σ ✓" // non-latin-1 chars only where the encoding supports them
		}
		b, err := encodeText(src, enc)
		if err != nil {
			t.Fatalf("encode %s: %v", enc, err)
		}
		got, gotEnc, ok := decodeText(b)
		if !ok || got != src {
			t.Errorf("round-trip %s: got (%q, %q, %v), want %q", enc, got, gotEnc, ok, src)
		}
	}
}

func TestEncodeLatin1Lossy(t *testing.T) {
	// A character outside latin-1 must fail loudly rather than corrupt the file.
	if _, err := encodeText("a—b", encLatin1); err == nil {
		t.Error("expected error encoding non-latin-1 char as latin-1, got nil")
	}
}

func TestDetectPageEncodingHandlesPartialUTF8Head(t *testing.T) {
	full := append(bytes.Repeat([]byte{'a'}, binarySniffBytes-2), []byte("€tail")...)
	head := full[:binarySniffBytes] // ends after only two of the three UTF-8 bytes
	if enc, binary := detectPageEncoding(head, false); enc != encUTF8 || binary {
		t.Fatalf("partial UTF-8 head classified as enc=%q binary=%v", enc, binary)
	}
	if enc, binary := detectPageEncoding([]byte{'c', 'a', 'f', 0xE9}, true); enc != encLatin1 || binary {
		t.Fatalf("complete Latin-1 file classified as enc=%q binary=%v", enc, binary)
	}
}
