package manualedit

import (
	"errors"
	"strconv"
	"unicode/utf8"
)

const recoveryPageBytes = 64 << 10

// StagedEditRecoveryPage contains only live staged bytes. The half-open
// original source range uses decimal strings to retain precision in JS.
// Offset and NextOffset delimit this page within the replacement text.
type StagedEditRecoveryPage struct {
	Revision    string `json:"revision"`
	Index       int    `json:"index"`
	Count       int    `json:"count"`
	SourceStart string `json:"sourceStart"`
	SourceEnd   string `json:"sourceEnd"`
	Offset      int    `json:"offset"`
	NextOffset  int    `json:"nextOffset"`
	TotalBytes  int    `json:"totalBytes"`
	Text        string `json:"text"`
}

// RecoveryPage reads staged replacements in original offset order, without
// opening the source or exposing text superseded by later edits or undo.
func (s *Session) RecoveryPage(revision string, index, offset int) (StagedEditRecoveryPage, error) {
	if !s.IsSourceBound() {
		return StagedEditRecoveryPage{}, ErrSessionSourceUnbound
	}
	current := s.binding.recoveryID + ":" + strconv.FormatUint(s.revision, 10)
	if revision != current && (revision != "" || index != 0 || offset != 0) {
		return StagedEditRecoveryPage{}, errors.New("staged edits changed, reopen recovery")
	}
	page := StagedEditRecoveryPage{Revision: current, Index: index, Offset: offset}

	// Original pieces remain ordered. Each gap, including the leading and
	// trailing gaps, is replaced by the added pieces between its neighbours.
	// Replace repacks these in document order, so we only need one slice.
	var start int64
	var from, to int
	var replacement []byte
	gap := func(end int64) {
		if start == end && from == to {
			return
		}
		if page.Count == index {
			page.SourceStart = strconv.FormatInt(start, 10)
			page.SourceEnd = strconv.FormatInt(end, 10)
			replacement = s.table.added[from:to]
		}
		page.Count++
		from = to
	}
	for _, p := range s.table.pieces {
		if p.source == pieceAdded {
			to += int(p.length)
			continue
		}
		gap(p.start)
		start = p.start + p.length
	}
	gap(s.originalSize)
	if page.Count == 0 {
		return StagedEditRecoveryPage{}, errors.New("there are no remaining staged changes to recover")
	}
	if index < 0 || index >= page.Count || offset < 0 || (offset != 0 && offset >= len(replacement)) {
		return StagedEditRecoveryPage{}, errors.New("invalid staged recovery range")
	}
	page.TotalBytes = len(replacement)
	end := offset + min(len(replacement)-offset, recoveryPageBytes)
	for end > offset && end < len(replacement) && !utf8.RuneStart(replacement[end]) {
		end--
	}
	if (end == offset && len(replacement) != 0) || !utf8.Valid(replacement[offset:end]) {
		return StagedEditRecoveryPage{}, errors.New("invalid UTF-8 staged recovery range")
	}
	page.Text = string(replacement[offset:end])
	page.NextOffset = end
	return page, nil
}
