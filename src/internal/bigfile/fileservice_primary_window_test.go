package bigfile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"novera/internal/bigfile/document"
	"novera/internal/bigfile/encodingx"
)

func TestPrimaryWindowPreservesLongLineAndExactHit(t *testing.T) {
	raw := strings.Repeat("abcδ", 2048) + "needle" + strings.Repeat("tail", 1024)
	service, meta, _ := openPrimaryWindowFixture(t, []byte(raw))
	var rebuilt strings.Builder
	for offset := int64(0); offset < int64(len(raw)); {
		page, err := service.GetNextWindow(meta.FileID, offset, 3072)
		if err != nil || page.StartByte != offset || page.NextByte <= offset || len(page.LineOffsets) != 1 {
			t.Fatalf("window at %d: %+v, err %v", offset, page, err)
		}
		rebuilt.WriteString(page.Text)
		offset = page.NextByte
	}
	if rebuilt.String() != raw {
		t.Fatalf("rendered %d bytes, expected %d", rebuilt.Len(), len(raw))
	}
	hit, err := service.GetMatchWindow(meta.FileID, int64(strings.Index(raw, "needle")), len("needle"), 4096)
	if err != nil || !hit.Found || hit.To-hit.From != len("needle") {
		t.Fatalf("long-line hit: %+v, err %v", hit, err)
	}
}

func TestJumpOnLongLineLFCanPageBackward(t *testing.T) {
	raw := strings.Repeat("a", 5000) + "\r\n" + strings.Repeat("b", 255) + "match"
	service, meta, _ := openPrimaryWindowFixture(t, []byte(raw))
	page, err := service.GetWindow(meta.FileID, 5001, 1024)
	if err != nil || page.StartByte != 5000 {
		t.Fatalf("jump start %d, err %v", page.StartByte, err)
	}
	prev, err := service.GetPrevWindow(meta.FileID, page.StartByte, 1024)
	if err != nil || prev.NextByte != page.StartByte {
		t.Fatalf("previous page ends at %d: %v", prev.NextByte, err)
	}
	hit, err := service.GetMatchWindow(meta.FileID, 5257, 5, 1024)
	if err != nil || !hit.Found || hit.Window.StartByte != 5000 {
		t.Fatalf("match window starts at %d, found %t: %v", hit.Window.StartByte, hit.Found, err)
	}
}

func TestHexPagesAdvanceToNextRow(t *testing.T) {
	service, meta, _ := openPrimaryWindowFixture(t, bytes.Repeat([]byte("x"), 65))
	for _, budget := range []int{1, 10, 16, 17, 31} {
		for start := int64(0); start < 65; {
			page, err := service.GetHexWindow(meta.FileID, start, budget)
			if err != nil || page.StartByte != start || page.NextByte <= start || !page.AtEof && page.NextByte%16 != 0 {
				t.Fatalf("budget %d, offset %d: %+v, err %v", budget, start, page, err)
			}
			start = page.NextByte
		}
	}
}

func TestPrimaryWindowKeepsCRLFTogether(t *testing.T) {
	for _, enc := range []string{"UTF-8", "UTF-16LE", "UTF-16BE"} {
		data, err := encodingx.EncodeString(enc, "first\r\nsecond\r\n")
		if err != nil {
			t.Fatal(err)
		}
		prefix, err := encodingx.EncodeString(enc, "first\r")
		if err != nil {
			t.Fatal(err)
		}
		bom := encodingx.BOMBytes(enc)
		service, meta, _ := openPrimaryWindowFixture(t, append(bom, data...))
		page, err := service.GetWindow(meta.FileID, 0, len(bom)+len(prefix))
		if err != nil || page.Text != "first" || page.NextByte >= int64(len(bom)+len(prefix)) {
			t.Fatalf("%s: %+v, err %v", enc, page, err)
		}
		next, err := service.GetNextWindow(meta.FileID, page.NextByte, 64)
		if err != nil || next.Text != "\nsecond" || !next.AtEOF {
			t.Fatalf("%s: %+v, err %v", enc, next, err)
		}
	}
}

func TestPrimaryWindowDisplaysMalformedUTF8WithByteAccurateOffsets(t *testing.T) {
	raw := append(bytes.Repeat([]byte("a"), defaultWindowBytes+1), []byte("b\x80\x80\xffok\nnext")...)
	service, meta, _ := openPrimaryWindowFixture(t, raw)
	page, err := service.GetNextWindow(meta.FileID, defaultWindowBytes+2, 64)
	if err != nil || page.Text != "���ok\nnext" || len(page.LineOffsets) != 2 || page.LineOffsets[1] != int64(len(raw)-4) {
		t.Fatalf("malformed UTF-8 preview: %+v, err %v", page, err)
	}
}

func TestPrimaryWindowsDecodeSupportedEncodingsWithExactRawOffsets(t *testing.T) {
	tests := []struct {
		name     string
		encoding string
		text     string
	}{
		{name: "utf8", encoding: "UTF-8", text: "первая 😀\r\nsecond 漢字\r\n"},
		{name: "utf16le", encoding: "UTF-16LE", text: "первая 😀\r\nsecond 漢字\r\n"},
		{name: "utf16be", encoding: "UTF-16BE", text: "первая 😀\r\nsecond 漢字\r\n"},
		{name: "windows1251", encoding: "Windows-1251", text: "первая строка\r\nвторая строка\r\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := encodingx.EncodeString(test.encoding, test.text)
			if err != nil {
				t.Fatal(err)
			}
			bom := encodingx.BOMBytes(test.encoding)
			raw := append(append([]byte(nil), bom...), encoded...)
			service, meta, _ := openPrimaryWindowFixture(t, raw)
			if meta.Encoding != test.encoding {
				t.Fatalf("detected encoding = %q, want %q", meta.Encoding, test.encoding)
			}

			secondText := strings.Index(test.text, "second")
			if secondText < 0 {
				secondText = strings.Index(test.text, "вторая")
			}
			prefix, err := encodingx.EncodeString(test.encoding, test.text[:secondText])
			if err != nil {
				t.Fatal(err)
			}
			secondOffset := int64(len(bom) + len(prefix))
			window, err := service.GetWindow(meta.FileID, secondOffset+2, 256)
			if err != nil {
				t.Fatal(err)
			}
			if window.Text != "second 漢字" && window.Text != "вторая строка" {
				t.Fatalf("decoded window = %q", window.Text)
			}
			if strings.ContainsRune(window.Text, '\uFFFD') {
				t.Fatalf("decoded window contains a replacement rune: %q", window.Text)
			}
			if window.StartByte != secondOffset || len(window.LineOffsets) != 1 || window.LineOffsets[0] != secondOffset {
				t.Fatalf("raw offsets = start %d lines %v, want %d", window.StartByte, window.LineOffsets, secondOffset)
			}
			if window.NextByte != int64(len(raw)) || !window.AtEOF || window.NextByte-window.StartByte > 256 {
				t.Fatalf("window bounds = %+v", window)
			}
		})
	}
}

func TestPrimaryWindowAlternatingNavigationRoundTripsAllEncodings(t *testing.T) {
	fixtures := []struct {
		name     string
		encoding string
		text     string
	}{
		{name: "utf8", encoding: "UTF-8", text: "α😀 one\rβ two\r\n漢 three\nfour 😀 five\r\nsix"},
		{name: "utf16le", encoding: "UTF-16LE", text: "α😀 one\rβ two\r\n漢 three\nfour 😀 five\r\nsix"},
		{name: "utf16be", encoding: "UTF-16BE", text: "α😀 one\rβ two\r\n漢 three\nfour 😀 five\r\nsix"},
		{name: "windows1251", encoding: "Windows-1251", text: "один\rдва\r\nтри\nчетыре\r\nпять"},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			encoded, err := encodingx.EncodeString(fixture.encoding, fixture.text)
			if err != nil {
				t.Fatal(err)
			}
			raw := append(append([]byte(nil), encodingx.BOMBytes(fixture.encoding)...), encoded...)
			service, meta, _ := openPrimaryWindowFixture(t, raw)

			const budget = 17
			forward := make([]Window, 0, 16)
			window, err := service.GetWindow(meta.FileID, 0, budget)
			if err != nil {
				t.Fatal(err)
			}
			forward = append(forward, window)
			for !window.AtEOF {
				next, nextErr := service.GetNextWindow(meta.FileID, window.NextByte, budget)
				if nextErr != nil {
					t.Fatal(nextErr)
				}
				if next.StartByte != window.NextByte || next.NextByte <= next.StartByte {
					t.Fatalf("non-progressing forward pair: %+v then %+v", window, next)
				}
				if next.NextByte-next.StartByte > budget {
					t.Fatalf("window [%d,%d) exceeds budget %d", next.StartByte, next.NextByte, budget)
				}
				if strings.ContainsRune(next.Text, '\uFFFD') {
					t.Fatalf("decoded window contains a replacement rune: %q", next.Text)
				}
				forward = append(forward, next)
				window = next
				if len(forward) > 100 {
					t.Fatal("forward navigation did not reach EOF")
				}
			}
			for index := len(forward) - 1; index > 0; index-- {
				previous, previousErr := service.GetPrevWindow(meta.FileID, forward[index].StartByte, budget)
				if previousErr != nil {
					t.Fatal(previousErr)
				}
				want := forward[index-1]
				if previous.StartByte != want.StartByte || previous.NextByte != forward[index].StartByte || previous.Text != want.Text {
					t.Fatalf(
						"reverse page %d = [%d,%d) %q, want [%d,%d) %q",
						index,
						previous.StartByte,
						previous.NextByte,
						previous.Text,
						want.StartByte,
						want.NextByte,
						want.Text,
					)
				}
			}
		})
	}
}

func TestPrimaryWindowsRejectInvalidBudgetsAndChangedSources(t *testing.T) {
	service, meta, path := openPrimaryWindowFixture(t, []byte("first\nsecond\n"))
	if _, err := service.GetWindow(meta.FileID, 0, -1); err == nil {
		t.Fatal("negative budget unexpectedly succeeded")
	}
	if _, err := service.GetWindow(meta.FileID, 0, defaultWindowBytes+1); err == nil {
		t.Fatal("oversized budget unexpectedly succeeded")
	}
	utf16, err := encodingx.EncodeString("UTF-16LE", strings.Repeat("wide ", 20))
	if err != nil {
		t.Fatal(err)
	}
	utf16 = append(encodingx.BOMBytes("UTF-16LE"), utf16...)
	utf16Service, utf16Meta, _ := openPrimaryWindowFixture(t, utf16)
	if _, err := utf16Service.GetWindow(utf16Meta.FileID, 0, 1); err == nil {
		t.Fatal("one-byte UTF-16 budget unexpectedly succeeded")
	}

	if err := os.WriteFile(path, []byte("other\nsource\nexpanded\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.GetWindow(meta.FileID, 0, 64); !errors.Is(err, document.ErrSourceChanged) {
		t.Fatalf("changed-source error = %v, want ErrSourceChanged", err)
	}
}

func TestPrimaryPreviousWindowHonorsLineLimitAndAdjacency(t *testing.T) {
	raw := bytes.Repeat([]byte("x\n"), windowLineTarget+50)
	service, meta, _ := openPrimaryWindowFixture(t, raw)
	first, err := service.GetWindow(meta.FileID, 0, defaultWindowBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.LineOffsets) != windowLineTarget {
		t.Fatalf("rows = %d, want %d", len(first.LineOffsets), windowLineTarget)
	}
	second, err := service.GetNextWindow(meta.FileID, first.NextByte, defaultWindowBytes)
	if err != nil {
		t.Fatal(err)
	}
	previous, err := service.GetPrevWindow(meta.FileID, second.StartByte, defaultWindowBytes)
	if err != nil {
		t.Fatal(err)
	}
	if previous.StartByte != first.StartByte || previous.NextByte != second.StartByte {
		t.Fatalf(
			"line-limited previous = [%d,%d), want [%d,%d)",
			previous.StartByte,
			previous.NextByte,
			first.StartByte,
			second.StartByte,
		)
	}
}

func TestPreviousAndTailWindowsConsumeDenseRowsFollowedByLongLine(t *testing.T) {
	raw := bytes.Repeat([]byte("x\n"), windowLineTarget-1)
	raw = append(raw, bytes.Repeat([]byte("long"), 3_000)...)
	raw = append(raw, '\n')
	service, meta, _ := openPrimaryWindowFixture(t, raw)

	previous, err := service.GetPrevWindow(meta.FileID, int64(len(raw)), defaultWindowBytes)
	if err != nil {
		t.Fatal(err)
	}
	if previous.StartByte != 0 || previous.NextByte != int64(len(raw)) ||
		len(previous.LineOffsets) != windowLineTarget {
		t.Fatalf("previous mixed window = %+v", previous)
	}

	tail, err := service.GetTailWindow(meta.FileID, defaultWindowBytes)
	if err != nil {
		t.Fatal(err)
	}
	if tail.StartByte != 0 || tail.NextByte != int64(len(raw)) ||
		len(tail.LineOffsets) != windowLineTarget || !tail.AtEOF {
		t.Fatalf("tail mixed window = %+v", tail)
	}
}

func TestTailWindowAcceptsBlankLinesAndBOMOnlySources(t *testing.T) {
	utf16Newline, err := encodingx.EncodeString("UTF-16LE", "\r\n")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		raw  []byte
	}{
		{name: "LF", raw: []byte("\n")},
		{name: "CRLF", raw: []byte("\r\n")},
		{
			name: "UTF-16LE CRLF",
			raw:  append(encodingx.BOMBytes("UTF-16LE"), utf16Newline...),
		},
		{name: "UTF-8 BOM only", raw: encodingx.BOMBytes("UTF-8")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, meta, _ := openPrimaryWindowFixture(t, test.raw)
			window, err := service.GetTailWindow(meta.FileID, 64)
			if err != nil {
				t.Fatal(err)
			}
			if window.StartByte < 0 || window.NextByte != int64(len(test.raw)) ||
				window.NextByte <= window.StartByte || !window.AtEOF {
				t.Fatalf("tail window = %+v, want bounded progress through %d bytes", window, len(test.raw))
			}
		})
	}
}

func TestGrowingViewerUsesOriginalExtentAndStrictMatches(t *testing.T) {
	const original = "one\ntwo\n"
	service, meta, path := openPrimaryWindowFixture(t, []byte(original))
	if _, err := service.GetWindow(meta.FileID, 0, 64); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString("three\n")
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	tail, err := service.GetTailWindow(meta.FileID, 64)
	if err != nil || tail.NextByte != meta.Size || !strings.Contains(tail.Text, "two") || strings.Contains(tail.Text, "three") {
		t.Fatalf("tail %+v, %v", tail, err)
	}
	if next, err := service.GetNextWindow(meta.FileID, 4, 64); err != nil || next.NextByte != meta.Size {
		t.Fatalf("next %+v, %v", next, err)
	}
	if prev, err := service.GetPrevWindow(meta.FileID, 4, 64); err != nil || prev.NextByte != 4 {
		t.Fatalf("previous %+v, %v", prev, err)
	}
	if _, err := service.GetMatchWindow(meta.FileID, 0, 3, 64); !errors.Is(err, document.ErrSourceChanged) {
		t.Fatalf("match on stale generation: %v", err)
	}
}

func TestTailWindowIncludesOddUTF16Byte(t *testing.T) {
	for _, name := range []string{"UTF-16LE", "UTF-16BE"} {
		text, err := encodingx.EncodeString(name, "one\ntwo")
		if err != nil {
			t.Fatal(err)
		}
		raw := append(append(encodingx.BOMBytes(name), text...), 0x61)
		service, meta, _ := openPrimaryWindowFixture(t, raw)
		tail, err := service.GetTailWindow(meta.FileID, 64)
		if err != nil || !tail.AtEOF || tail.NextByte != meta.Size || !strings.Contains(tail.Text, "two\uFFFD") {
			t.Fatalf("%s tail %+v, %v", name, tail, err)
		}
		next, err := service.GetNextWindow(meta.FileID, meta.Size-1, 1)
		if err != nil || !next.AtEOF || !strings.Contains(next.Text, "\uFFFD") {
			t.Fatalf("%s dangling byte %+v, %v", name, next, err)
		}
	}
}

func openPrimaryWindowFixture(t *testing.T, raw []byte) (*FileService, FileMeta, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "window.txt")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewFileService()
	meta, err := service.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = service.CloseFile(meta.FileID)
	})
	return service, meta, path
}
