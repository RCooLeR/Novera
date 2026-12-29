package schemadiff

import (
	"context"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unsafe"
)

// ParseColumns retains the column-only compatibility API. Call ParseTable when
// completeness, constraints, indexes, and options are required for comparison.
func ParseColumns(ddl []byte) []Column {
	parsed := ParseTable(ddl)
	if parsed.Status != ParseComplete {
		return nil
	}
	return parsed.Items
}

// ParseTable parses one complete, semicolon-terminated CREATE TABLE statement.
// It never returns ParseComplete for truncated, over-budget, or unsupported DDL.
func ParseTable(ddl []byte) ParsedTable {
	parsed, _ := ParseTableContext(context.Background(), ddl)
	return parsed
}

// ParseTableContext is the cancellable form of ParseTable. SQL syntax and
// completeness failures remain explicit ParseUnknown results; cancellation is
// returned separately so callers cannot publish a partial comparison as an
// ordinary unknown schema.
func ParseTableContext(ctx context.Context, ddl []byte) (ParsedTable, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ParsedTable{}, err
	}
	if len(ddl) > MaxStatementBytes {
		return unknownParsedTable(fmt.Sprintf("CREATE TABLE statement exceeds %d-byte limit", MaxStatementBytes)), nil
	}
	parsed, err := parseTableDDLContext(ctx, ddl)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ParsedTable{}, ctxErr
		}
		return unknownParsedTable(err.Error()), nil
	}
	if err := ctx.Err(); err != nil {
		return ParsedTable{}, err
	}
	return parsed, nil
}

// ParseTableReader is the chunk-independent bounded reader form of ParseTable.
// At most MaxStatementBytes+1 bytes are read, regardless of reader behavior.
func ParseTableReader(reader io.Reader) ParsedTable {
	if reader == nil {
		return unknownParsedTable("CREATE TABLE reader is nil")
	}
	data, err := io.ReadAll(io.LimitReader(reader, MaxStatementBytes+1))
	if err != nil {
		return unknownParsedTable("read CREATE TABLE statement: " + err.Error())
	}
	return ParseTable(data)
}

// ParsedTableRetainedBytes returns a conservative charge for the parsed
// table's retained slice backing and string data. It intentionally includes
// private canonical forms because service-level aggregate admission must bound
// actual retained parser state, not only the JSON-visible definitions.
func ParsedTableRetainedBytes(parsed ParsedTable) int64 {
	total := uint64(unsafe.Sizeof(parsed))
	add := func(value uint64) {
		if value > math.MaxInt64 || total > math.MaxInt64-value {
			total = math.MaxInt64
			return
		}
		total += value
	}
	add(uint64(cap(parsed.Items)) * uint64(unsafe.Sizeof(Column{})))
	add(uint64(cap(parsed.Constraints)) * uint64(unsafe.Sizeof(SchemaElement{})))
	add(uint64(cap(parsed.Indexes)) * uint64(unsafe.Sizeof(SchemaElement{})))
	add(uint64(cap(parsed.Options)) * uint64(unsafe.Sizeof(TableOption{})))
	for _, value := range []string{parsed.Reason, parsed.tableIdentity, parsed.tableDisplay, parsed.modifiers} {
		add(uint64(len(value)))
	}
	for _, column := range parsed.Items {
		add(uint64(len(column.Name) + len(column.Definition) + len(column.canonical) + len(column.identity)))
	}
	for _, constraint := range parsed.Constraints {
		add(uint64(len(constraint.Definition) + len(constraint.canonical)))
	}
	for _, index := range parsed.Indexes {
		add(uint64(len(index.Definition) + len(index.canonical)))
	}
	for _, option := range parsed.Options {
		add(uint64(len(option.Name) + len(option.Value) + len(option.canonical)))
	}
	return int64(total)
}

// TableRetainedBytes extends ParsedTableRetainedBytes with the outer table and
// compatibility-column storage retained by Diff.
func TableRetainedBytes(table Table) int64 {
	total := uint64(ParsedTableRetainedBytes(table.Definition))
	add := func(value uint64) {
		if value > math.MaxInt64 || total > math.MaxInt64-value {
			total = math.MaxInt64
			return
		}
		total += value
	}
	add(uint64(unsafe.Sizeof(table)))
	add(uint64(len(table.Name)))
	add(uint64(cap(table.Columns)) * uint64(unsafe.Sizeof(Column{})))
	for _, column := range table.Columns {
		add(uint64(len(column.Name) + len(column.Definition) + len(column.canonical) + len(column.identity)))
	}
	return int64(total)
}

func unknownParsedTable(reason string) ParsedTable {
	return ParsedTable{
		Items:       []Column{},
		Constraints: []SchemaElement{},
		Indexes:     []SchemaElement{},
		Options:     []TableOption{},
		Status:      ParseUnknown,
		Reason:      reason,
	}
}

func newParsedTable() ParsedTable {
	return ParsedTable{
		Items:       []Column{},
		Constraints: []SchemaElement{},
		Indexes:     []SchemaElement{},
		Options:     []TableOption{},
		Status:      ParseComplete,
		parsed:      true,
	}
}

func parseTableDDLContext(ctx context.Context, ddl []byte) (ParsedTable, error) {
	if err := ctx.Err(); err != nil {
		return ParsedTable{}, err
	}
	lexed, err := lexDDLContext(ctx, ddl)
	if err != nil {
		return ParsedTable{}, err
	}
	if err := ctx.Err(); err != nil {
		return ParsedTable{}, err
	}
	if lexed.warning != "" {
		return ParsedTable{}, fmt.Errorf("unsupported dialect ambiguity: %s", lexed.warning)
	}
	tokens := lexed.tokens
	if len(tokens) == 0 {
		return ParsedTable{}, fmt.Errorf("CREATE TABLE statement is empty")
	}

	parsed := newParsedTable()
	pos, modifiers, err := parseCreateTablePrefix(tokens)
	if err != nil {
		return ParsedTable{}, err
	}
	parsed.modifiers = modifiers
	identity, display, next, err := parseIdentifierPath(tokens, pos)
	if err != nil {
		return ParsedTable{}, err
	}
	parsed.tableIdentity = identity
	parsed.tableDisplay = display
	pos = next
	if pos >= len(tokens) || tokens[pos].raw != "(" {
		return ParsedTable{}, fmt.Errorf("unsupported CREATE TABLE form: expected a parenthesized table definition")
	}
	bodyClose, err := matchingParen(tokens, pos)
	if err != nil {
		return ParsedTable{}, err
	}
	if len(tokens) == 0 || tokens[len(tokens)-1].raw != ";" {
		return ParsedTable{}, fmt.Errorf("CREATE TABLE statement is incomplete or lacks a terminating semicolon")
	}
	for i := bodyClose + 1; i < len(tokens)-1; i++ {
		if i%schemaContextCheckInterval == 0 {
			if err := ctx.Err(); err != nil {
				return ParsedTable{}, err
			}
		}
		if tokens[i].raw == ";" {
			return ParsedTable{}, fmt.Errorf("multiple statements or an early terminator are unsupported")
		}
	}

	entries, err := splitBodyEntries(tokens[pos+1 : bodyClose])
	if err != nil {
		return ParsedTable{}, err
	}
	if len(entries) > MaxSchemaEntryCount {
		return ParsedTable{}, fmt.Errorf("schema entry count exceeds limit of %d", MaxSchemaEntryCount)
	}
	for i, entry := range entries {
		if i%64 == 0 {
			if err := ctx.Err(); err != nil {
				return ParsedTable{}, err
			}
		}
		if err := appendSchemaEntry(&parsed, entry); err != nil {
			return ParsedTable{}, err
		}
	}
	if len(parsed.Items) > MaxColumnCount {
		return ParsedTable{}, fmt.Errorf("column count exceeds limit of %d", MaxColumnCount)
	}
	if _, duplicate := indexColumns(parsed.Items); duplicate != "" {
		return ParsedTable{}, fmt.Errorf("duplicate column identity %q is unsupported", duplicate)
	}

	options, err := parseTableOptions(tokens[bodyClose+1 : len(tokens)-1])
	if err != nil {
		return ParsedTable{}, err
	}
	parsed.Options = options
	if err := ctx.Err(); err != nil {
		return ParsedTable{}, err
	}
	parsed.integrity = parsedTableIntegrity(parsed)
	if err := ctx.Err(); err != nil {
		return ParsedTable{}, err
	}
	return parsed, nil
}

func parseCreateTablePrefix(tokens []sqlToken) (int, string, error) {
	pos := 0
	if !tokenIsKeywordAt(tokens, pos, "create") {
		return 0, "", fmt.Errorf("expected CREATE TABLE statement")
	}
	pos++
	if tokenIsKeywordAt(tokens, pos, "or") && tokenIsKeywordAt(tokens, pos+1, "replace") {
		pos += 2
	}
	modifiers := make([]string, 0, 2)
	for pos < len(tokens) {
		switch {
		case tokenIsKeywordAt(tokens, pos, "temporary") || tokenIsKeywordAt(tokens, pos, "temp"):
			modifiers = append(modifiers, "temporary")
			pos++
		case tokenIsKeywordAt(tokens, pos, "unlogged"):
			modifiers = append(modifiers, "unlogged")
			pos++
		case (tokenIsKeywordAt(tokens, pos, "global") || tokenIsKeywordAt(tokens, pos, "local")) && tokenIsKeywordAt(tokens, pos+1, "temporary"):
			modifiers = append(modifiers, strings.ToLower(tokens[pos].raw)+" temporary")
			pos += 2
		default:
			goto modifiersDone
		}
	}

modifiersDone:
	if !tokenIsKeywordAt(tokens, pos, "table") {
		return 0, "", fmt.Errorf("unsupported CREATE form: expected TABLE keyword")
	}
	pos++
	if tokenIsKeywordAt(tokens, pos, "if") && tokenIsKeywordAt(tokens, pos+1, "not") && tokenIsKeywordAt(tokens, pos+2, "exists") {
		pos += 3
	}
	sort.Strings(modifiers)
	return pos, strings.Join(modifiers, " "), nil
}

func parseIdentifierPath(tokens []sqlToken, pos int) (identity, display string, next int, err error) {
	parts := make([]string, 0, 2)
	rawParts := make([]string, 0, 2)
	partKeys := make([]string, 0, 2)
	for {
		if pos >= len(tokens) || !isIdentifierToken(tokens[pos]) {
			return "", "", pos, fmt.Errorf("expected table identifier")
		}
		value := identifierValue(tokens[pos])
		if value == "" {
			return "", "", pos, fmt.Errorf("empty table identifier is unsupported")
		}
		if len(value) > MaxIdentifierBytes {
			return "", "", pos, fmt.Errorf("table identifier exceeds %d bytes", MaxIdentifierBytes)
		}
		parts = append(parts, value)
		rawParts = append(rawParts, tokens[pos].raw)
		partKeys = append(partKeys, identifierTokenKey(tokens[pos]))
		pos++
		if pos >= len(tokens) || tokens[pos].raw != "." {
			break
		}
		pos++
		if len(parts) >= 3 {
			return "", "", pos, fmt.Errorf("table identifiers with more than three qualification segments are unsupported")
		}
	}
	var key strings.Builder
	for _, partKey := range partKeys {
		key.WriteString(strconv.Itoa(len(partKey)))
		key.WriteByte(':')
		key.WriteString(partKey)
		key.WriteByte('|')
	}
	return key.String(), strings.Join(rawParts, "."), pos, nil
}

func matchingParen(tokens []sqlToken, open int) (int, error) {
	if open >= len(tokens) || tokens[open].raw != "(" {
		return 0, fmt.Errorf("expected opening parenthesis")
	}
	depth := 0
	for i := open; i < len(tokens); i++ {
		switch tokens[i].raw {
		case "(":
			depth++
			if depth > MaxNestingDepth {
				return 0, fmt.Errorf("DDL nesting exceeds limit of %d", MaxNestingDepth)
			}
		case ")":
			depth--
			if depth == 0 {
				return i, nil
			}
			if depth < 0 {
				return 0, fmt.Errorf("unexpected closing parenthesis")
			}
		}
	}
	return 0, fmt.Errorf("truncated CREATE TABLE body: closing parenthesis is missing")
}

func splitBodyEntries(tokens []sqlToken) ([][]sqlToken, error) {
	if len(tokens) == 0 {
		return [][]sqlToken{}, nil
	}
	entries := make([][]sqlToken, 0, minInt(len(tokens)/3+1, MaxSchemaEntryCount))
	start := 0
	depth := 0
	for i, token := range tokens {
		switch token.raw {
		case "(":
			depth++
			if depth > MaxNestingDepth {
				return nil, fmt.Errorf("schema entry nesting exceeds limit of %d", MaxNestingDepth)
			}
		case ")":
			depth--
			if depth < 0 {
				return nil, fmt.Errorf("unbalanced schema entry parenthesis")
			}
		case ",":
			if depth == 0 {
				if i == start {
					return nil, fmt.Errorf("empty schema entry is unsupported")
				}
				entries = append(entries, tokens[start:i])
				if len(entries) > MaxSchemaEntryCount {
					return nil, fmt.Errorf("schema entry count exceeds limit of %d", MaxSchemaEntryCount)
				}
				start = i + 1
			}
		case ";":
			if depth == 0 {
				return nil, fmt.Errorf("statement terminator inside CREATE TABLE body")
			}
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("unbalanced schema entry parenthesis")
	}
	if start == len(tokens) {
		return nil, fmt.Errorf("trailing comma leaves an incomplete schema entry")
	}
	entries = append(entries, tokens[start:])
	return entries, nil
}

type schemaEntryKind uint8

const (
	entryColumn schemaEntryKind = iota + 1
	entryConstraint
	entryIndex
)

func appendSchemaEntry(parsed *ParsedTable, entry []sqlToken) error {
	if len(entry) == 0 {
		return fmt.Errorf("empty schema entry")
	}
	if definitionSpan(entry) > MaxDefinitionBytes {
		return fmt.Errorf("schema entry exceeds %d-byte definition limit", MaxDefinitionBytes)
	}
	kind, err := classifySchemaEntry(entry)
	if err != nil {
		return err
	}
	if kind == entryColumn {
		column, err := parseColumn(entry)
		if err != nil {
			return err
		}
		parsed.Items = append(parsed.Items, column)
		if len(parsed.Items) > MaxColumnCount {
			return fmt.Errorf("column count exceeds limit of %d", MaxColumnCount)
		}
		return nil
	}
	if err := validateTableElement(entry, kind); err != nil {
		return err
	}
	element := SchemaElement{Definition: renderTokens(entry), canonical: canonicalTokens(entry, false)}
	if kind == entryIndex {
		parsed.Indexes = append(parsed.Indexes, element)
	} else {
		parsed.Constraints = append(parsed.Constraints, element)
	}
	return nil
}

func classifySchemaEntry(entry []sqlToken) (schemaEntryKind, error) {
	first := entry[0]
	if first.kind == tokenQuotedIdentifier {
		return entryColumn, nil
	}
	if first.kind != tokenWord {
		return 0, fmt.Errorf("schema entry at offset %d does not begin with an identifier", first.start)
	}
	switch strings.ToLower(first.raw) {
	case "primary", "foreign", "check", "constraint":
		return entryConstraint, nil
	case "key", "index", "fulltext", "spatial":
		return entryIndex, nil
	case "unique":
		if tokenIsKeywordAt(entry, 1, "key") || tokenIsKeywordAt(entry, 1, "index") {
			return entryIndex, nil
		}
		return entryConstraint, nil
	case "like", "exclude", "period":
		return 0, fmt.Errorf("unsupported table-level schema clause %q", first.raw)
	default:
		return entryColumn, nil
	}
}
