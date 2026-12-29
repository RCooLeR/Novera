package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestReopenLegacyEncodingPreservesRevisionAndBytes(t *testing.T) {
	root := t.TempDir()
	s := New()
	if _, err := s.Open(root); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		text string
	}{
		{"windows-1250", []byte{0xa3}, "Ł"},
		{"windows-1251", []byte{0xcf, 0xf0, 0xe8, 0xe2, 0xe5, 0xf2}, "Привет"},
		{"windows-1252", []byte{0x93, 0x94}, "“”"},
		{"iso-8859-1", []byte{0xe9}, "é"},
		{"shift-jis", []byte{0x82, 0xa0}, "あ"},
		{"gbk", []byte{0xd6, 0xd0}, "中"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, tc.name)
			if err := os.WriteFile(path, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			first, err := s.ReadFile(tc.name)
			if err != nil || first.Encoding != encLatin1 {
				t.Fatalf("fallback: %v %v", first, err)
			}
			got, err := s.ReadFileWithEncoding(tc.name, tc.name)
			if err != nil || got.Encoding != tc.name || got.Revision != first.Revision || got.Content != tc.text {
				t.Fatalf("reopen: %v %v", got, err)
			}
			if _, err := s.WriteFile(tc.name, got.Content+"!", got.Revision, got.Encoding); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, append(tc.data, '!')) {
				t.Fatalf("after saving: %x %v", data, err)
			}
		})
	}
}

func TestLegacyEncodingRefusesLossyText(t *testing.T) {
	if _, err := decodeLegacyText([]byte{0x82}, "shift-jis"); err == nil {
		t.Fatal("accepted a truncated double-byte character")
	}
	if _, err := encodeText("Привет", "windows-1252"); err == nil {
		t.Fatal("accepted unrepresentable text")
	}
}
