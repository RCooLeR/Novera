package manualedit

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"novera/internal/bigfile/document"
)

type recoverySource int64

func (r recoverySource) Size() int64 { return int64(r) }
func (recoverySource) VerifiedReader(context.Context) (document.ReaderAtSize, error) {
	panic("recovery must not open or read the source")
}
func (recoverySource) ValidateContext(context.Context, func(int64, int64)) error {
	panic("recovery must not read the source")
}

func TestRecoveryPageTracksOnlyLiveBytes(t *testing.T) {
	const size = 1<<54 + 1
	s, err := NewSourceBoundSession(size, "source", 1, recoverySource(size), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	// Replace one byte, then edit the insertion itself and delete the final byte.
	for _, edit := range []Edit{
		{Start: 0, End: 1, Text: []byte("aXb")},
		{Start: 1, End: 2, Text: []byte("🙂")},
		{Start: s.originalSize + 4, End: s.originalSize + 5},
	} {
		if err := s.ApplyEdit(edit); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.RecoveryPage("", 0, 0)
	if err != nil || first.Revision == "" || first.Count != 2 || first.Text != "a🙂b" || first.SourceStart != "0" || first.SourceEnd != "1" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	last, err := s.RecoveryPage(first.Revision, 1, 0)
	if err != nil || last.Text != "" || last.SourceStart != strconv.FormatInt(size-1, 10) || last.SourceEnd != strconv.FormatInt(size, 10) {
		t.Fatalf("last page = %+v, %v", last, err)
	}
	if err := s.Undo(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecoveryPage(first.Revision, 0, 0); err == nil {
		t.Fatal("accepted a page cursor after undo")
	}
	if err := s.Undo(); err != nil {
		t.Fatal(err)
	}
	if page, err := s.RecoveryPage("", 0, 0); err != nil || page.Count != 1 || page.Text != "aXb" {
		t.Fatalf("after undo = %+v, %v", page, err)
	}
}

func TestRecoveryPageBoundsAndUTF8(t *testing.T) {
	s, err := NewSourceBoundSession(0, "empty", 1, recoverySource(0), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("x", recoveryPageBytes-1) + "🌱\n"
	if err := s.ApplyEdit(Edit{Text: []byte(text)}); err != nil {
		t.Fatal(err)
	}
	first, err := s.RecoveryPage("", 0, 0)
	if err != nil || first.SourceStart != "0" || first.SourceEnd != "0" || first.NextOffset != recoveryPageBytes-1 ||
		first.TotalBytes != len(text) || !utf8.ValidString(first.Text) {
		t.Fatalf("first page length = %d, %v", len(first.Text), err)
	}
	next, err := s.RecoveryPage(first.Revision, 0, first.NextOffset)
	if err != nil || next.Offset != first.NextOffset || next.NextOffset != len(text) || first.Text+next.Text != text {
		t.Fatalf("next page length = %d, %v", len(next.Text), err)
	}
	for _, bad := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, recoveryPageBytes}, {0, len(text)}} {
		if _, err := s.RecoveryPage(first.Revision, bad[0], bad[1]); err == nil {
			t.Errorf("accepted invalid index/offset %v", bad)
		}
	}
	if _, err := s.RecoveryPage("", 0, first.NextOffset); err == nil {
		t.Fatal("accepted an unversioned continuation")
	}
	if err := s.ApplyEdit(Edit{End: int64(len(text))}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecoveryPage("", 0, 0); err == nil {
		t.Fatal("offered recovery of a cancelled insertion")
	}
}
