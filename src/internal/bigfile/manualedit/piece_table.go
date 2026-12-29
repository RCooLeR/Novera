package manualedit

import (
	"errors"
	"math"
)

const DefaultMaxInsertedBytes int64 = 8 * 1024 * 1024

var (
	ErrInsertedTextTooLarge = errors.New("inserted text exceeds the per-edit safe limit")
	ErrLiveInsertedLimit    = errors.New("live inserted text exceeds the session memory limit")
	ErrPieceCountLimit      = errors.New("piece count exceeds the session memory limit")
	ErrEditSizeOverflow     = errors.New("edited document size exceeds the supported range")
)

type Range struct {
	Start int64
	End   int64
}

type Edit struct {
	Start int64
	End   int64
	Text  []byte
}

type Progress struct {
	BytesWritten int64
	BytesTotal   int64
}

type WriteOptions struct {
	Progress func(Progress)
}

type pieceSource uint8

const (
	pieceOriginal pieceSource = iota
	pieceAdded
)

type piece struct {
	source pieceSource
	start  int64
	length int64
}

// PieceTable is mutable and intentionally unsynchronized. It is safe as a
// single-owner staging structure; concurrent mutation/readers need an external
// lock or immutable snapshot handoff.
type PieceTable struct {
	originalSize    int64
	size            int64
	maxEditText     int64
	maxLiveInserted int64
	maxPieces       int
	added           []byte
	pieces          []piece
	modified        []Range
}

func NewPieceTable(size int64) *PieceTable {
	if size < 0 {
		size = 0
	}
	pt := &PieceTable{
		originalSize:    size,
		size:            size,
		maxEditText:     DefaultMaxInsertedBytes,
		maxLiveInserted: DefaultMaxLiveInsertedBytes,
		maxPieces:       DefaultMaxPieceCount,
	}
	if size > 0 {
		pt.pieces = []piece{{source: pieceOriginal, start: 0, length: size}}
	}
	return pt
}

func (pt *PieceTable) SetMaxInsertedBytes(limit int64) {
	if limit > 0 {
		pt.maxEditText = limit
		pt.maxLiveInserted = limit
	}
}

func (pt *PieceTable) setLimits(limits Limits) {
	pt.maxEditText = limits.MaxEditTextBytes
	pt.maxLiveInserted = limits.MaxLiveInsertedBytes
	pt.maxPieces = limits.MaxPieceCount
}

func (pt *PieceTable) Size() int64 {
	return pt.size
}

// OriginalSize is the source size captured when the table was built. Comparing
// it to the source's current size before a save detects a source that changed
// (shrank/grew/was replaced) since staging began.
func (pt *PieceTable) OriginalSize() int64 {
	return pt.originalSize
}

func (pt *PieceTable) ModifiedRanges() []Range {
	out := make([]Range, len(pt.modified))
	copy(out, pt.modified)
	return out
}

func (pt *PieceTable) Replace(start int64, end int64, text []byte) error {
	if err := pt.validateReplace(start, end, text); err != nil {
		return err
	}
	if len(pt.pieces) > maxInt()-2 {
		return ErrPieceCountLimit
	}

	newPieces := make([]piece, 0, len(pt.pieces)+2)
	cursor := int64(0)
	inserted := false

	for _, current := range pt.pieces {
		pieceStart := cursor
		pieceEnd := cursor + current.length

		if pieceEnd <= start || pieceStart >= end {
			if !inserted && pieceStart >= end {
				newPieces = appendInsertedPiece(newPieces, -1, int64(len(text)))
				inserted = true
			}
			newPieces = append(newPieces, current)
			cursor = pieceEnd
			continue
		}

		if pieceStart < start {
			newPieces = append(newPieces, piece{
				source: current.source,
				start:  current.start,
				length: start - pieceStart,
			})
		}
		if !inserted {
			newPieces = appendInsertedPiece(newPieces, -1, int64(len(text)))
			inserted = true
		}
		if pieceEnd > end {
			skip := end - pieceStart
			newPieces = append(newPieces, piece{
				source: current.source,
				start:  current.start + skip,
				length: pieceEnd - end,
			})
		}

		cursor = pieceEnd
	}

	if !inserted {
		newPieces = appendInsertedPiece(newPieces, -1, int64(len(text)))
	}

	var liveInserted int64
	for _, current := range newPieces {
		if current.source != pieceAdded {
			continue
		}
		if current.length > math.MaxInt64-liveInserted {
			return ErrLiveInsertedLimit
		}
		liveInserted += current.length
	}
	if pt.maxLiveInserted > 0 && liveInserted > pt.maxLiveInserted {
		return ErrLiveInsertedLimit
	}
	if liveInserted > int64(maxInt()) {
		return ErrLiveInsertedLimit
	}

	// Repack only added bytes that remain live. This gives the cumulative
	// memory cap deterministic semantics and does not retain dead append data.
	newAdded := make([]byte, 0, int(liveInserted))
	for idx := range newPieces {
		current := &newPieces[idx]
		if current.source != pieceAdded {
			continue
		}
		newStart := int64(len(newAdded))
		if current.start == -1 {
			newAdded = append(newAdded, text...)
		} else {
			from := current.start
			to := from + current.length
			if from < 0 || to < from || to > int64(len(pt.added)) {
				return errors.New("piece table contains an invalid added-text range")
			}
			newAdded = append(newAdded, pt.added[from:to]...)
		}
		current.start = newStart
	}
	// Only now do all added pieces refer to the same buffer. Before repacking,
	// the -1 insertion marker can look contiguous with an existing piece.
	newPieces = normalizePieces(newPieces)
	if pt.maxPieces > 0 && len(newPieces) > pt.maxPieces {
		return ErrPieceCountLimit
	}

	pt.added = newAdded
	pt.pieces = newPieces
	pt.size = pt.size - (end - start) + int64(len(text))
	pt.recordModifiedRange(start, max64(end, start+int64(len(text))))
	return nil
}

func (pt *PieceTable) validateReplace(start int64, end int64, text []byte) error {
	if pt == nil {
		return errors.New("piece table is required")
	}
	if start < 0 || end < 0 {
		return errors.New("edit offsets must be non-negative")
	}
	if end < start {
		return errors.New("end offset must be greater than or equal to start offset")
	}
	if start > pt.size || end > pt.size {
		return errors.New("edit range is beyond end of document")
	}
	if pt.maxEditText > 0 && int64(len(text)) > pt.maxEditText {
		return ErrInsertedTextTooLarge
	}
	remaining := pt.size - (end - start)
	if int64(len(text)) > math.MaxInt64-remaining {
		return ErrEditSizeOverflow
	}
	return nil
}

func (pt *PieceTable) pieceCount() int {
	if pt == nil {
		return 0
	}
	return len(pt.pieces)
}

func (pt *PieceTable) liveInsertedBytes() int64 {
	if pt == nil {
		return 0
	}
	return int64(len(pt.added))
}

func (pt *PieceTable) residentBytes() (int64, error) {
	if pt == nil {
		return 0, nil
	}
	pieceBytes, err := checkedMemoryProduct(int64(len(pt.pieces)), pieceAccountingBytes)
	if err != nil {
		return 0, err
	}
	rangeBytes, err := checkedMemoryProduct(int64(len(pt.modified)), rangeAccountingBytes)
	if err != nil {
		return 0, err
	}
	return checkedMemorySum(
		int64(len(pt.added)),
		pieceBytes,
		rangeBytes,
	)
}

func appendInsertedPiece(pieces []piece, start int64, length int64) []piece {
	if length <= 0 {
		return pieces
	}
	return append(pieces, piece{source: pieceAdded, start: start, length: length})
}

func normalizePieces(in []piece) []piece {
	out := make([]piece, 0, len(in))
	for _, current := range in {
		if current.length <= 0 {
			continue
		}
		if len(out) == 0 {
			out = append(out, current)
			continue
		}
		last := &out[len(out)-1]
		if last.source == current.source && last.start+last.length == current.start {
			last.length += current.length
			continue
		}
		out = append(out, current)
	}
	return out
}

func (pt *PieceTable) recordModifiedRange(start int64, end int64) {
	if end < start {
		end = start
	}
	next := Range{Start: start, End: end}
	if len(pt.modified) == 0 {
		pt.modified = append(pt.modified, next)
		return
	}

	merged := make([]Range, 0, len(pt.modified)+1)
	inserted := false
	for _, current := range pt.modified {
		if next.End < current.Start {
			if !inserted {
				merged = append(merged, next)
				inserted = true
			}
			merged = append(merged, current)
			continue
		}
		if current.End < next.Start {
			merged = append(merged, current)
			continue
		}
		next.Start = min64(next.Start, current.Start)
		next.End = max64(next.End, current.End)
	}
	if !inserted {
		merged = append(merged, next)
	}
	pt.modified = merged
}
