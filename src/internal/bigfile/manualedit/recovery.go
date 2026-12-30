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
	current := s.RevisionToken()
	if revision != current && (revision != "" || index != 0 || offset != 0) {
		return StagedEditRecoveryPage{}, errors.New("staged edits changed, reopen recovery")
	}
	page := StagedEditRecoveryPage{Revision: current, Index: index, Offset: offset}

	var replacement []byte
	s.table.visitChanges(func(e Edit, _ int64) {
		if page.Count == index {
			page.SourceStart = strconv.FormatInt(e.Start, 10)
			page.SourceEnd = strconv.FormatInt(e.End, 10)
			replacement = e.Text
		}
		page.Count++
	})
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

// RevisionToken also distinguishes a newly prepared session at the same
// path, generation and edit count from the one that was discarded.
func (s *Session) RevisionToken() string {
	if !s.IsSourceBound() {
		return ""
	}
	return s.binding.recoveryID + ":" + strconv.FormatUint(s.revision, 10)
}
