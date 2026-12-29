package manualedit

import (
	"io"
)

func (pt *PieceTable) sourceRangeForTransformedRange(start int64, end int64) Range {
	if pt == nil {
		return Range{}
	}
	if end < start {
		end = start
	}
	start = clamp64(start, 0, pt.size)
	end = clamp64(end, 0, pt.size)
	if start == end {
		anchor := pt.sourceOffsetForTransformedPosition(start)
		return Range{Start: anchor, End: anchor}
	}

	var out Range
	foundOriginal := false
	cursor := int64(0)
	for _, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		if current.source == pieceOriginal && start < pieceEnd && end > pieceStart {
			overlapStart := max64(start, pieceStart)
			overlapEnd := min64(end, pieceEnd)
			sourceStart := current.start + (overlapStart - pieceStart)
			sourceEnd := current.start + (overlapEnd - pieceStart)
			if !foundOriginal {
				out = Range{Start: sourceStart, End: sourceEnd}
				foundOriginal = true
			} else {
				out.Start = min64(out.Start, sourceStart)
				out.End = max64(out.End, sourceEnd)
			}
		}
		cursor = pieceEnd
	}
	if foundOriginal {
		return out
	}

	anchor := pt.sourceOffsetForTransformedPosition(start)
	return Range{Start: anchor, End: anchor}
}

func (pt *PieceTable) sourceRangeToTransformedRange(start int64, end int64) (Range, bool) {
	if pt == nil {
		return Range{}, false
	}
	if end < start {
		end = start
	}
	start = clamp64(start, 0, pt.originalSize)
	end = clamp64(end, 0, pt.originalSize)
	if start == end {
		pos, ok := pt.transformedPositionForSourceOffset(start)
		if !ok {
			return Range{}, false
		}
		return Range{Start: pos, End: pos}, true
	}

	var out Range
	var covered int64
	foundOriginal := false
	cursor := int64(0)
	for _, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		if current.source == pieceOriginal && start < current.start+current.length && end > current.start {
			sourceStart := max64(start, current.start)
			sourceEnd := min64(end, current.start+current.length)
			transformedStart := pieceStart + (sourceStart - current.start)
			transformedEnd := pieceStart + (sourceEnd - current.start)
			if !foundOriginal {
				out = Range{Start: transformedStart, End: transformedEnd}
				foundOriginal = true
			} else {
				out.Start = min64(out.Start, transformedStart)
				out.End = max64(out.End, transformedEnd)
			}
			covered += sourceEnd - sourceStart
		}
		cursor = pieceEnd
	}
	if !foundOriginal || covered != end-start {
		return Range{}, false
	}
	return out, true
}

// transformedRangeToSourceRange maps a transformed half-open range back to a
// conservative source span. Boundaries inside added text map to the source gap
// between adjacent original pieces; pure insertions map to a zero-width span.
func (pt *PieceTable) transformedRangeToSourceRange(start int64, end int64) (Range, bool) {
	if pt == nil || start < 0 || end < start || end > pt.size {
		return Range{}, false
	}
	if start == end {
		before, ok := pt.sourceImmediatelyBefore(start)
		if !ok {
			return Range{}, false
		}
		after, ok := pt.sourceImmediatelyAfter(start)
		if !ok || after < before {
			return Range{}, false
		}
		return Range{Start: before, End: after}, true
	}
	sourceStart, ok := pt.sourceBoundaryForRangeStart(start)
	if !ok {
		return Range{}, false
	}
	sourceEnd, ok := pt.sourceBoundaryForRangeEnd(end)
	if !ok || sourceEnd < sourceStart {
		return Range{}, false
	}
	return Range{Start: sourceStart, End: sourceEnd}, true
}

func (pt *PieceTable) sourceBoundaryForRangeStart(pos int64) (int64, bool) {
	if pt == nil || pos < 0 || pos > pt.size {
		return 0, false
	}
	if pos == pt.size {
		return pt.originalSize, true
	}
	cursor := int64(0)
	for idx, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		if pos >= pieceStart && pos < pieceEnd {
			if current.source == pieceOriginal {
				return current.start + (pos - pieceStart), true
			}
			before, _, ok := pt.sourceGapAroundAddedPiece(idx)
			return before, ok
		}
		cursor = pieceEnd
	}
	return 0, false
}

func (pt *PieceTable) sourceBoundaryForRangeEnd(pos int64) (int64, bool) {
	if pt == nil || pos < 0 || pos > pt.size {
		return 0, false
	}
	if pos == 0 {
		return 0, true
	}
	cursor := int64(0)
	for idx, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		if pos > pieceStart && pos <= pieceEnd {
			if current.source == pieceOriginal {
				return current.start + (pos - pieceStart), true
			}
			_, after, ok := pt.sourceGapAroundAddedPiece(idx)
			return after, ok
		}
		cursor = pieceEnd
	}
	return 0, false
}

func (pt *PieceTable) sourceGapAroundAddedPiece(index int) (int64, int64, bool) {
	if pt == nil || index < 0 || index >= len(pt.pieces) || pt.pieces[index].source != pieceAdded {
		return 0, 0, false
	}
	before := int64(0)
	for idx := index - 1; idx >= 0; idx-- {
		current := pt.pieces[idx]
		if current.source == pieceOriginal {
			before = current.start + current.length
			break
		}
	}
	after := pt.originalSize
	for idx := index + 1; idx < len(pt.pieces); idx++ {
		current := pt.pieces[idx]
		if current.source == pieceOriginal {
			after = current.start
			break
		}
	}
	if after < before {
		return 0, 0, false
	}
	return before, after, true
}

func (pt *PieceTable) sourceImmediatelyBefore(pos int64) (int64, bool) {
	if pt == nil || pos < 0 || pos > pt.size {
		return 0, false
	}
	if pos == 0 {
		return 0, true
	}
	cursor := int64(0)
	for idx, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		if pos > pieceStart && pos <= pieceEnd {
			if current.source == pieceOriginal {
				return current.start + (pos - pieceStart), true
			}
			before, _, ok := pt.sourceGapAroundAddedPiece(idx)
			return before, ok
		}
		cursor = pieceEnd
	}
	if pt.size == 0 {
		return 0, true
	}
	return 0, false
}

func (pt *PieceTable) sourceImmediatelyAfter(pos int64) (int64, bool) {
	if pt == nil || pos < 0 || pos > pt.size {
		return 0, false
	}
	if pos == pt.size {
		return pt.originalSize, true
	}
	cursor := int64(0)
	for idx, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		if pos >= pieceStart && pos < pieceEnd {
			if current.source == pieceOriginal {
				return current.start + (pos - pieceStart), true
			}
			_, after, ok := pt.sourceGapAroundAddedPiece(idx)
			return after, ok
		}
		cursor = pieceEnd
	}
	return 0, false
}

func (pt *PieceTable) transformedPositionForSourceOffset(sourceOffset int64) (int64, bool) {
	if pt == nil {
		return 0, false
	}
	sourceOffset = clamp64(sourceOffset, 0, pt.originalSize)
	cursor := int64(0)
	for _, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		if current.source == pieceOriginal && sourceOffset >= current.start && sourceOffset <= current.start+current.length {
			return pieceStart + (sourceOffset - current.start), true
		}
		cursor = pieceEnd
	}
	if sourceOffset == pt.originalSize {
		return pt.size, true
	}
	return 0, false
}

func (pt *PieceTable) sourceOffsetForTransformedPosition(pos int64) int64 {
	if pt == nil {
		return 0
	}
	pos = clamp64(pos, 0, pt.size)
	cursor := int64(0)
	previousOriginalEnd := int64(0)
	for idx, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length
		if current.source == pieceOriginal {
			if pos >= pieceStart && pos <= pieceEnd {
				return current.start + clamp64(pos-pieceStart, 0, current.length)
			}
			previousOriginalEnd = current.start + current.length
		} else if pos >= pieceStart && pos <= pieceEnd {
			if previousOriginalEnd > 0 || pieceStart == 0 {
				return previousOriginalEnd
			}
			if next, ok := nextOriginalStart(pt.pieces[idx+1:]); ok {
				return next
			}
			return previousOriginalEnd
		}
		cursor = pieceEnd
	}
	return pt.originalSize
}

func nextOriginalStart(pieces []piece) (int64, bool) {
	for _, current := range pieces {
		if current.source == pieceOriginal {
			return current.start, true
		}
	}
	return 0, false
}

func clamp64(value int64, low int64, high int64) int64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func min64(a int64, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func max64(a int64, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

type syncWriter interface {
	io.Writer
	Sync() error
}
