package manualedit

import (
	"errors"
	"testing"
)

func TestViewerStagingBoundsLiveChanges(t *testing.T) {
	limits := DefaultLimits()
	limits.MaxEditCount = 1
	s, err := NewSourceBoundSession(10, "source", 1, recoverySource(10), limits)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= DefaultLimits().MaxEditCount; i++ {
		if err := s.ApplyStagedEdit(Edit{Start: 2, End: int64(min(3, 2+i)), Text: []byte{byte('a' + i%2)}}); err != nil {
			t.Fatalf("stage %d: %v", i, err)
		}
	}
	if s.EditCount() != 1 || len(s.history) != 0 || len(s.table.added) != 1 {
		t.Fatal("superseded edits retained")
	}
	token := s.RevisionToken()
	if err := s.ApplyStagedEdit(Edit{Start: 5, End: 6}); !errors.Is(err, ErrEditCountLimit) || s.RevisionToken() != token {
		t.Fatalf("disjoint edit over limit: %v", err)
	}
	if err := s.ApplyStagedEdit(Edit{Start: 2, End: 3}); err != nil || s.HasEdits() || s.Size() != 10 {
		t.Fatalf("removed insertion remains dirty: %v", err)
	}
}

func TestViewerStagingMapsOriginalBytes(t *testing.T) {
	s, err := NewSourceBoundSession(10, "source", 1, recoverySource(10), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range []Edit{
		{Start: 8, End: 10},
		{Start: 3, End: 6, Text: []byte("Z")},
		{Start: 1, End: 1, Text: []byte("++")},
	} {
		if err := s.ApplyStagedEdit(edit); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []int64{0, 3, 4, 5, 5, 5, 6, 7, 8, 8, 8} {
		if got, ok := s.MapOriginalOffset(int64(i)); !ok || got != want {
			t.Fatalf("byte %d mapped to %d, want %d", i, got, want)
		}
	}
}
