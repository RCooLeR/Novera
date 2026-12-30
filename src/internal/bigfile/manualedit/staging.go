package manualedit

import "errors"

// Each gap between original spans is a live replacement, including pure
// insertions and deletions. Replace packs added bytes in document order.
func (pt *PieceTable) visitChanges(visit func(Edit, int64)) {
	var source, edited int64
	var from, to int
	gap := func(end int64) {
		if source != end || from != to {
			visit(Edit{Start: source, End: end, Text: pt.added[from:to]}, edited)
			edited += int64(to - from)
			from = to
		}
	}
	for _, p := range pt.pieces {
		if p.source == pieceAdded {
			to += int(p.length)
			continue
		}
		gap(p.start)
		source = p.start + p.length
		edited += p.length
	}
	gap(pt.originalSize)
}

// ApplyStagedEdit retains only live changes for the viewer, which does not
// expose undo history. The separate ApplyEdit API keeps its undo semantics.
func (s *Session) ApplyStagedEdit(edit Edit) error {
	if !s.IsSourceBound() {
		return ErrSessionSourceUnbound
	}
	if len(s.history) != 0 {
		return errors.New("cannot compact a session with undo history")
	}
	if s.revision == ^uint64(0) {
		return ErrSessionRevisionExhausted
	}
	if err := s.table.validateReplace(edit.Start, edit.End, edit.Text); err != nil {
		return err
	}
	bytes, err := checkedMemorySum(s.table.liveInsertedBytes(), int64(len(edit.Text)))
	if err != nil {
		return ErrTransientMemoryLimit
	}
	if err := s.preflightEstimate(s.liveChanges+1, bytes, 0, 0); err != nil {
		return err
	}
	// Replace allocates new pieces and a new added buffer before publication.
	// The shallow copy keeps the previous state intact on a failed limit.
	next := *s.table
	next.modified = nil
	if err := next.Replace(edit.Start, edit.End, edit.Text); err != nil {
		return err
	}
	next.modified = nil
	next.visitChanges(func(e Edit, start int64) {
		next.modified = append(next.modified, Range{Start: start, End: start + int64(len(e.Text))})
	})
	if len(next.modified) > s.limits.MaxEditCount {
		return ErrEditCountLimit
	}
	s.table = &next
	s.liveChanges = len(next.modified)
	s.resumeByte = edit.Start
	s.revision++
	return nil
}

// MapOriginalOffset follows the surviving byte, including insertions before
// it. A replaced or deleted byte lands at the start of its replacement.
func (s *Session) MapOriginalOffset(offset int64) (int64, bool) {
	if s == nil || offset < 0 || offset > s.originalSize {
		return 0, false
	}
	if offset == s.originalSize {
		return s.Size(), true
	}
	var edited, gapStart int64
	for _, p := range s.table.pieces {
		if p.source == pieceOriginal {
			if offset < p.start {
				return gapStart, true
			}
			if offset < p.start+p.length {
				return edited + (offset - p.start), true
			}
			gapStart = edited + p.length
		}
		edited += p.length
	}
	return gapStart, true
}
