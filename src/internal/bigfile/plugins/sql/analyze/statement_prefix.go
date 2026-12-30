package analyze

import "fmt"

type targetPrefixProof struct {
	kind  RegionKind
	start int64
}

// targetPrefixDetector independently tracks the first statement tokens so a
// valid INSERT/REPLACE ... INTO or CREATE ... TABLE prefix cannot disappear
// merely because its keywords are separated by more than analyzerCarrySize.
// It retains only fixed-size token state; the table name still remains subject
// to MaxIdentifierBytes in the precise parser.
type targetPrefixDetector struct {
	stage      uint8 // 0:first token; 1:CREATE-like; 2:INSERT/REPLACE; 3:irrelevant
	token      [16]byte
	tokenLen   uint8
	overflow   bool
	tokenStart int64
	start      int64
	kind       RegionKind
}

func (d *targetPrefixDetector) Irrelevant() bool { return d.stage == 3 }

func (d *targetPrefixDetector) Step(c byte, offset int64) (targetPrefixProof, bool) {
	if isCompoundWordByte(c) {
		if d.tokenLen == 0 && !d.overflow {
			d.tokenStart = offset
		}
		if int(d.tokenLen) < len(d.token) {
			d.token[d.tokenLen] = asciiLower(c)
			d.tokenLen++
		} else {
			d.overflow = true
		}
		return targetPrefixProof{}, false
	}
	return d.finishToken()
}

func (d *targetPrefixDetector) finishToken() (targetPrefixProof, bool) {
	if d.tokenLen == 0 && !d.overflow {
		return targetPrefixProof{}, false
	}
	token := ""
	if !d.overflow {
		token = string(d.token[:d.tokenLen])
	}
	tokenStart := d.tokenStart
	d.tokenLen = 0
	d.overflow = false

	switch d.stage {
	case 0:
		switch token {
		case "create", "recreate":
			d.stage = 1
			d.start = tokenStart
			d.kind = RegionCreate
		case "insert":
			d.stage = 2
			d.start = tokenStart
			d.kind = RegionInsert
		case "replace":
			d.stage = 2
			d.start = tokenStart
			d.kind = RegionReplace
		default:
			d.stage = 3
		}
	case 1:
		if token == "table" {
			d.stage = 3
			return targetPrefixProof{kind: d.kind, start: d.start}, true
		}
		switch token {
		case "view", "index", "database", "schema", "sequence", "type", "domain",
			"trigger", "procedure", "proc", "function", "event", "rule", "package", "module", "macro":
			d.stage = 3
		}
	case 2:
		if token == "into" {
			d.stage = 3
			return targetPrefixProof{kind: d.kind, start: d.start}, true
		}
	}
	return targetPrefixProof{}, false
}

func (d *targetPrefixDetector) Finish() (targetPrefixProof, bool) { return d.finishToken() }

func (d *targetPrefixDetector) UnresolvedData() (targetPrefixProof, bool) {
	if d.stage != 2 {
		return targetPrefixProof{}, false
	}
	return targetPrefixProof{kind: d.kind, start: d.start}, true
}

func (d *targetPrefixDetector) Reset() { *d = targetPrefixDetector{} }

func verifyTargetPrefixOwnership(state *regionBoundaryState, proof targetPrefixProof) error {
	if state != nil && state.active {
		region := state.ref.table.Regions[state.ref.index]
		if region.Kind == proof.kind && region.StartOffset == proof.start {
			return nil
		}
	}
	return fmt.Errorf("%w: %s prefix at byte %d was not resolved within the %d-byte lookahead",
		ErrUnresolvedStatementPrefix, proof.kind, proof.start, analyzerCarrySize)
}

func unresolvedTargetPrefixError(proof targetPrefixProof) error {
	return fmt.Errorf("%w: unsupported %s prefix at byte %d", ErrUnresolvedStatementPrefix, proof.kind, proof.start)
}

type compoundPrefixDetector struct {
	stage         uint8 // 0:first; 1:DDL object; 2:after BEGIN; 3:irrelevant; 4:CREATE TYPE; 5:EXECUTE; 6:SET
	token         [16]byte
	tokenLen      uint8
	overflow      bool
	create        bool
	definerHazard bool
	useDatabase   bool
	externalDDL   bool
	changes       DataChanges
}

func (d *compoundPrefixDetector) Step(c byte) bool {
	d.definerHazard = false
	if d.stage == 3 {
		return false
	}
	if isCompoundWordByte(c) {
		if int(d.tokenLen) < len(d.token) {
			d.token[d.tokenLen] = asciiLower(c)
			d.tokenLen++
		} else {
			d.overflow = true
		}
		return false
	}
	return d.finishToken()
}

func (d *compoundPrefixDetector) finishToken() bool {
	if d.tokenLen == 0 && !d.overflow {
		return false
	}
	token := ""
	if !d.overflow {
		token = string(d.token[:d.tokenLen])
	}
	d.tokenLen = 0
	d.overflow = false
	if d.stage == 0 {
		switch token {
		case "create", "recreate":
			d.create = true
			d.stage = 1
		case "alter", "replace":
			d.externalDDL = token == "alter"
			d.stage = 1
		case "execute":
			d.stage = 5
		case "set":
			d.stage = 6
		case "begin":
			d.stage = 2
		case "use":
			d.useDatabase = true
			d.stage = 3
		case "update", "delete", "truncate":
			switch token {
			case "update":
				d.changes = updateRows
			case "delete":
				d.changes = deleteRows
			case "truncate":
				d.changes = truncateTable
			}
			d.stage = 3
		case "declare", "copy", "do", "if", "loop", "while", "for", "repeat":
			return true
		default:
			d.stage = 3
		}
		return false
	}
	if d.stage == 2 {
		switch token {
		case "transaction", "work", "deferred", "immediate", "exclusive":
			d.stage = 3
			return false
		default:
			return true
		}
	}
	if d.stage == 4 {
		if token == "body" {
			return true
		}
		d.stage = 3
		return false
	}
	if d.stage == 5 {
		if token == "block" {
			return true
		}
		d.stage = 3
		return false
	}
	if d.stage == 6 {
		switch token {
		case "term":
			return true
		case "session", "local":
			return false
		case "search_path":
			d.useDatabase = true
		}
		d.stage = 3
		return false
	}
	switch token {
	case "definer":
		// An unquoted MySQL account such as user@host can otherwise hit the
		// ordinary CREATE USER stop token before PROCEDURE/TRIGGER/FUNCTION/EVENT
		// appears, hiding the routine body and its internal semicolons.
		d.definerHazard = true
		return true
	case "begin", "trigger", "procedure", "proc", "function", "event", "rule", "package", "module", "macro":
		return true
	case "type":
		if d.create {
			d.stage = 4
		} else {
			d.stage = 3
		}
	case "into", "table", "view", "index", "database", "schema", "sequence",
		"user", "role", "server", "tablespace", "extension", "collation", "domain",
		"operator", "aggregate", "policy", "publication", "subscription":
		if token == "index" && d.create {
			d.externalDDL = true
		}
		// These object kinds cannot own table extraction regions. Stop probing so
		// an object name or expression token cannot be mistaken for a routine.
		d.stage = 3
	}
	return false
}

func (d *compoundPrefixDetector) Reset() {
	*d = compoundPrefixDetector{}
}

func (d *compoundPrefixDetector) Finish() bool {
	d.definerHazard = false
	return d.finishToken()
}

func (d *compoundPrefixDetector) PotentialCompoundPrefix() bool {
	return d.stage == 1 || d.stage == 2 || d.stage == 4 || d.stage == 5 || d.stage == 6
}

func (d *compoundPrefixDetector) Irrelevant() bool { return d.stage == 3 }

func (d *compoundPrefixDetector) DefinerHazard() bool { return d.definerHazard }

func (d *compoundPrefixDetector) AllowParsedCreateTable() {
	d.stage = 3
	d.definerHazard = false
}

type dollarQuoteDetector struct {
	state     uint8 // 0: idle; 1: saw boundary '$'; 2: valid tag body
	prevIdent bool
}

func (d *dollarQuoteDetector) Step(c byte) bool {
	switch d.state {
	case 0:
		if c == '$' && !d.prevIdent {
			d.state = 1
			d.prevIdent = false
		} else {
			d.prevIdent = isDollarIdentByte(c)
		}
	case 1:
		switch {
		case c == '$':
			return true
		case isASCIIAlpha(c) || c == '_' || c >= 0x80:
			d.state = 2
		default:
			d.state = 0
			d.prevIdent = isDollarIdentByte(c)
		}
	case 2:
		switch {
		case c == '$':
			return true
		case isASCIIWord(c) || c >= 0x80:
		default:
			d.state = 0
			d.prevIdent = isDollarIdentByte(c)
		}
	}
	return false
}

func ordinaryPayloadBytes(data []byte) int {
	for i, c := range data {
		switch c {
		case ';', '\n', '\r', '$', '<':
			return i
		}
	}
	return len(data)
}

func isDollarIdentByte(c byte) bool {
	return isASCIIWord(c) || c == '$' || c >= 0x80
}

func (d *dollarQuoteDetector) Reset() {
	*d = dollarQuoteDetector{}
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isASCIIWord(c byte) bool {
	return isASCIIAlpha(c) || (c >= '0' && c <= '9') || c == '_'
}

func isCompoundWordByte(c byte) bool {
	return isASCIIWord(c) || c == '$' || c >= 0x80
}
