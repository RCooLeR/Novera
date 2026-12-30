package analyze

import (
	"context"
	"errors"
	"fmt"
)

func ensureTable(tables map[tableIdentity]*Table, database string, name string) (*Table, error) {
	identity := tableIdentity{database: database, table: name}
	table, ok := tables[identity]
	if ok {
		return table, nil
	}
	if len(tables) >= MaxTableCount {
		return nil, &LimitError{Kind: LimitTables, Limit: MaxTableCount, Observed: len(tables) + 1}
	}
	table = &Table{
		Name:         displayTableName(database, name),
		Database:     database,
		TableName:    name,
		CreateOffset: -1,
		InsertOffset: -1,
	}
	tables[identity] = table
	return table, nil
}

type regionRef struct {
	table *Table
	index int
}

type regionCandidate struct {
	database string
	table    string
	kind     RegionKind
	offset   int64
}

// Each keyword search already emits offsets in increasing order. Merge
// their heads, breaking ties by kind just as the previous sort did.
type candidateLists [3][]regionCandidate

func (lists *candidateLists) add(c regionCandidate) {
	i := 0
	switch c.kind {
	case RegionInsert:
		i = 1
	case RegionReplace:
		i = 2
	}
	lists[i] = append(lists[i], c)
}

func (lists *candidateLists) next() *regionCandidate {
	first := -1
	for i, list := range lists {
		if len(list) > 0 && (first < 0 || list[0].offset < lists[first][0].offset) {
			first = i
		}
	}
	if first < 0 {
		return nil
	}
	c := &lists[first][0]
	lists[first] = lists[first][1:]
	return c
}

type regionBoundaryState struct {
	sourceSize         int64
	trailingWhitespace int64
	mergePrevious      bool
	reserved           int
	names              map[string]string
	values             []valueRun
	candidates         candidateLists
	active             bool
	ref                regionRef
	hasContent         bool
	prevLess           bool
	bomState           uint8 // 0: undecided; 1: EF; 2: EF BB; 3: resolved
	client             clientCommandDetector
	compound           compoundPrefixDetector
	seenDatabase       bool
	externalDDL        bool
	changes            DataChanges
	dollar             dollarQuoteDetector
	target             targetPrefixDetector
}

func (s *regionBoundaryState) appendRegion(table *Table, kind RegionKind, offset int64, count *int) (regionRef, error) {
	if table == nil || count == nil {
		return regionRef{}, errors.New("SQL analyzer region state is unavailable")
	}
	if *count >= MaxRegionCount {
		return regionRef{}, &LimitError{Kind: LimitRegions, Limit: MaxRegionCount, Observed: *count + 1}
	}
	index := len(table.Regions)
	// Once we have seen a representative prefix, use its density to
	// size the next allocation for busy tables. Bound extrapolation and
	// share the reservation budget across the whole file. A skewed dump
	// falls back to append without changing the actual region limit.
	if index >= 256 && index == cap(table.Regions) && offset > s.sourceSize/16 && offset <= s.sourceSize/2 {
		remaining := int(float64(index) * float64(s.sourceSize-offset) / float64(offset))
		extra := min(remaining+index/16, MaxRegionCount-*count-s.reserved)
		if extra > index/2 {
			regions := make([]Region, index, index+extra)
			copy(regions, table.Regions)
			table.Regions = regions
			s.reserved += extra
		}
	}
	table.Regions = append(table.Regions, Region{Kind: kind, StartOffset: offset, EndOffset: -1})
	*count++
	return regionRef{table: table, index: index}, nil
}

// MaxMergedInsertBytes also bounds the fixture sampler's multi-statement
// input. A larger region must contain exactly one statement.
const MaxMergedInsertBytes = 1 << 20

// A dense run of small INSERTs can otherwise exhaust the region budget.
// Check the raw gap, since a comment in the masked stream looks like spaces.
func (s *regionBoundaryState) canMergeInsert(ref regionRef, raw []byte, windowStart int64) bool {
	if ref.index < 256 {
		return false
	}
	current := ref.table.Regions[ref.index]
	previous := ref.table.Regions[ref.index-1]
	if current.Kind != RegionInsert || previous.Kind != RegionInsert || previous.EndOffset < windowStart-s.trailingWhitespace {
		return false
	}
	start := max(int64(0), previous.EndOffset-windowStart)
	end := current.StartOffset - windowStart
	if start > end || end > int64(len(raw)) || end < 0 {
		return false
	}
	for _, b := range raw[start:end] {
		if !isSQLSpace(b) {
			return false
		}
	}
	return true
}

func resolveRegionBoundaries(scan, raw []byte, windowStart int64, candidates candidateLists, state *regionBoundaryState, tables map[tableIdentity]*Table, count *int) error {
	if state == nil || tables == nil || count == nil {
		return errors.New("SQL analyzer boundary state is unavailable")
	}
	activate := func(candidate regionCandidate) (bool, error) {
		if state.client.AmbiguousSameLine() {
			// Candidate activation precedes consumption of its first byte. Refuse
			// immediately when an unknown client-owned segment earlier on this
			// physical line made SQL semicolon ownership ambiguous; do not rely on
			// the client detector reaching the candidate's trailing word boundary.
			return false, fmt.Errorf("%w: %s candidate at byte %d follows an ambiguous client segment",
				ErrUnsupportedCompoundStatement, candidate.kind, candidate.offset)
		}
		if state.active {
			active := state.ref.table.Regions[state.ref.index]
			return false, fmt.Errorf("%w: %s statement at byte %d contains %s statement at byte %d before its terminator",
				ErrAmbiguousStatement, active.Kind, active.StartOffset, candidate.kind, candidate.offset)
		}
		// INSERT/REPLACE text inside a CREATE TRIGGER body or after a WITH
		// prefix does not own the surrounding statement's byte range. Only a
		// small explicitly safe set of wrapper prefixes may ignore such a nested
		// candidate; unknown prefixes fail closed rather than risking ownership.
		if state.hasContent {
			if state.compound.PotentialCompoundPrefix() {
				return false, fmt.Errorf("%w: %s candidate at byte %d is nested in a compound prefix",
					ErrUnsupportedCompoundStatement, candidate.kind, candidate.offset)
			}
			// A candidate that starts on a new physical line while an unknown,
			// unterminated statement is still open may be client-script payload
			// (for example SQL*Plus SPOOL output followed by dumped SQL). Treat
			// that composition like other client-managed bodies. Activation runs
			// before the first candidate byte is consumed, so classify it here
			// rather than waiting for the line detector to finish the keyword.
			if state.compound.Irrelevant() && state.client.state == clientLineLeading {
				return false, fmt.Errorf("%w: %s candidate at byte %d follows an unterminated client line",
					ErrUnsupportedCompoundStatement, candidate.kind, candidate.offset)
			}
			return false, fmt.Errorf("%w: %s candidate at byte %d does not own the statement prefix",
				ErrAmbiguousStatement, candidate.kind, candidate.offset)
		}
		table, err := ensureTable(tables, candidate.database, candidate.table)
		if err != nil {
			return false, err
		}
		if candidate.kind == RegionCreate {
			if table.CreateOffset < 0 || candidate.offset < table.CreateOffset {
				table.CreateOffset = candidate.offset
			}
		} else if table.InsertOffset < 0 || candidate.offset < table.InsertOffset {
			table.InsertOffset = candidate.offset
		}
		ref, err := state.appendRegion(table, candidate.kind, candidate.offset, count)
		if err != nil {
			return false, err
		}
		state.mergePrevious = state.canMergeInsert(ref, raw, windowStart)
		state.active = true
		state.ref = ref
		return true, nil
	}

	defer func() {
		i := len(raw)
		for i > 0 && isSQLSpace(raw[i-1]) {
			i--
		}
		if i > 0 {
			state.trailingWhitespace = int64(len(raw) - i)
		} else {
			state.trailingWhitespace += int64(len(raw))
		}
	}()
	next := candidates.next()
	values := state.values
	for i := 0; i < len(scan); i++ {
		c := scan[i]
		offset := windowStart + int64(i)
		for next != nil && next.offset <= offset {
			if _, err := activate(*next); err != nil {
				return err
			}
			next = candidates.next()
		}
		for len(values) > 0 && values[0].start < i {
			values = values[1:]
		}
		// An opening parenthesis rules out a line command. Runs have no
		// unmasked words, hazards or terminators. Still require proof of
		// ownership and visit every new statement candidate.
		if len(values) > 0 && values[0].start == i && state.active && state.hasContent &&
			(state.client.state == clientLineIgnored || state.client.state == clientLineLeading) &&
			state.target.Irrelevant() && state.compound.Irrelevant() && !state.prevLess && state.dollar.state == 0 &&
			(next == nil || next.offset >= windowStart+int64(values[0].end)) {
			if values[0].multiline {
				state.client.resetLine()
			}
			state.client.state = clientLineIgnored
			i = values[0].end - 1
			state.dollar.prevIdent = isDollarIdentByte(scan[i])
			continue
		}
		// Once the SQL prefix and physical line are classified, ordinary
		// payload bytes only affect the previous identifier byte. Never
		// skip a new candidate, a possible hazard or a line/statement end.
		if state.active && state.hasContent && state.client.state == clientLineIgnored &&
			state.target.Irrelevant() && state.compound.Irrelevant() && !state.prevLess && state.dollar.state == 0 {
			end := len(scan)
			if next != nil {
				end = int(next.offset - windowStart)
			}
			if n := ordinaryPayloadBytes(scan[i:end]); n > 0 {
				i += n - 1
				state.dollar.prevIdent = isDollarIdentByte(scan[i])
				continue
			}
		}
		if state.consumeLeadingBOM(c, offset) {
			continue
		}
		if state.prevLess && c == '<' {
			return fmt.Errorf("%w at byte %d: Oracle block label", ErrUnsupportedLexicalConstruct, offset-1)
		}
		state.prevLess = c == '<'
		if hazard := state.client.Step(c, state.hasContent, state.compound.Irrelevant()); hazard != clientNoHazard {
			return clientHazardError(hazard, offset)
		}
		if !state.compound.Irrelevant() && state.compound.Step(c) {
			// The precise bounded CREATE TABLE parser may already have proven
			// ownership of the legacy CREATE DEFINER=... TABLE spelling accepted
			// by this analyzer. That exact active region is safe; every other
			// DEFINER-bearing CREATE remains fail-closed because an unquoted
			// account name can otherwise hide a later routine object token.
			if state.compound.DefinerHazard() && state.active &&
				state.ref.table.Regions[state.ref.index].Kind == RegionCreate {
				state.compound.AllowParsedCreateTable()
			} else {
				return fmt.Errorf("%w at byte %d", ErrUnsupportedCompoundStatement, offset)
			}
		}
		if state.dollar.Step(c) {
			return fmt.Errorf("%w at byte %d", ErrUnsupportedCompoundStatement, offset)
		}
		if !state.target.Irrelevant() {
			if proof, ok := state.target.Step(c, offset); ok {
				if err := verifyTargetPrefixOwnership(state, proof); err != nil {
					return err
				}
			}
		}
		// Masked literals and comments leave runs of spaces. The first
		// space closes any token. Subsequent spaces cannot start a candidate
		// or change the detectors. Always visit real line breaks.
		if c == ' ' {
			for i+1 < len(scan) && scan[i+1] == ' ' {
				i++
			}
			continue
		}
		if c == ';' {
			if state.compound.useDatabase {
				if state.seenDatabase || *count > 0 {
					return fmt.Errorf("%w: database switch at byte %d; analyze one database at a time", ErrAmbiguousStatement, offset)
				}
				state.seenDatabase = true
			}
			if proof, ok := state.target.UnresolvedData(); ok {
				return unresolvedTargetPrefixError(proof)
			}
			if state.active {
				region := &state.ref.table.Regions[state.ref.index]
				region.EndOffset = offset + 1
				if state.mergePrevious {
					table := state.ref.table
					previous := &table.Regions[state.ref.index-1]
					if region.EndOffset-previous.StartOffset <= MaxMergedInsertBytes {
						previous.EndOffset = region.EndOffset
						table.Regions = table.Regions[:state.ref.index]
						*count--
					}
				}
				state.active = false
				state.ref = regionRef{}
			}
			state.hasContent = false
			state.externalDDL = state.externalDDL || state.compound.externalDDL
			state.changes |= state.compound.changes
			state.compound.Reset()
			state.dollar.Reset()
			state.target.Reset()
			continue
		}
		if !isSQLSpace(c) {
			state.hasContent = true
		}
	}
	for next != nil {
		if _, err := activate(*next); err != nil {
			return err
		}
		next = candidates.next()
	}
	return nil
}

func (s *regionBoundaryState) consumeLeadingBOM(c byte, offset int64) bool {
	if s.bomState == 3 || offset > 2 || s.hasContent {
		s.bomState = 3
		return false
	}
	switch s.bomState {
	case 0:
		if offset == 0 && c == 0xef {
			s.bomState = 1
			return true
		}
		s.bomState = 3
		return false
	case 1:
		if offset == 1 && c == 0xbb {
			s.bomState = 2
			return true
		}
	case 2:
		if offset == 2 && c == 0xbf {
			s.bomState = 3
			return true
		}
	}
	// An incomplete/malformed BOM is live content, so a later keyword cannot
	// silently be promoted to statement ownership.
	s.bomState = 3
	s.hasContent = true
	return false
}

func isSQLSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', '\f', '\v':
		return true
	default:
		return false
	}
}

func finalizeRegions(ctx context.Context, tables map[tableIdentity]*Table, count int, sourceSize int64) error {
	observed := 0
	for _, table := range tables {
		// Candidate offsets are sorted in each non-overlapping committed
		// window, and a region must close before the next one can open.
		var previousEnd int64
		for _, region := range table.Regions {
			if observed&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			observed++
			if region.StartOffset < previousEnd || region.EndOffset <= region.StartOffset || region.EndOffset > sourceSize {
				return fmt.Errorf("invalid exact SQL table region [%d,%d) for source size %d", region.StartOffset, region.EndOffset, sourceSize)
			}
			previousEnd = region.EndOffset
		}
	}
	if observed != count {
		return fmt.Errorf("SQL analyzer region count changed: retained %d, expected %d", observed, count)
	}
	return ctx.Err()
}
