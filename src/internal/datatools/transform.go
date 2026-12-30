package datatools

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"novera/internal/bigfile/plugins/csv"
)

// --- SQL dump cleanup presets (streaming regex transforms) ---

// DumpTransform selects which cleanup transforms to apply to a SQL dump. Empty
// string fields mean "leave unchanged".
type DumpTransform struct {
	RemoveDefiner     bool   `json:"removeDefiner"`     // strip DEFINER=user@host clauses
	DropAutoIncrement bool   `json:"dropAutoIncrement"` // strip table-option AUTO_INCREMENT=N
	Engine            string `json:"engine"`            // rewrite ENGINE=… (e.g. "InnoDB")
	Charset           string `json:"charset"`           // rewrite (DEFAULT) CHARSET/CHARACTER SET
	Collation         string `json:"collation"`         // rewrite COLLATE …
	FromDatabase      string `json:"fromDatabase"`      // rename this database…
	ToDatabase        string `json:"toDatabase"`        // …to this (both required for the rename)
}

// DumpTransformSummary reports a transform run.
type DumpTransformSummary struct {
	BytesIn      int64 `json:"bytesIn"`
	BytesOut     int64 `json:"bytesOut"`
	Replacements int   `json:"replacements"`
}

var (
	reRemainingDefiner = regexp.MustCompile(`(?i)\bDEFINER\s*(?:=|$)`)
	reDefinerQuoted    = regexp.MustCompile("(?i)\\s+DEFINER\\s*=\\s*`(?:``|[^`])+`\\s*@\\s*`(?:``|[^`])+`")
	reDefinerBare      = regexp.MustCompile(`(?i)\s+DEFINER\s*=\s*[A-Za-z0-9_.$%-]+\s*@\s*[A-Za-z0-9_.$%-]+`)
	reAutoInc          = regexp.MustCompile(`(?i)\s+AUTO_INCREMENT\s*=\s*\d+`)
	reEngine           = regexp.MustCompile(`(?i)(ENGINE\s*=\s*)\w+`)
	reCharset          = regexp.MustCompile(`(?i)((?:DEFAULT\s+)?(?:CHARSET|CHARACTER\s+SET)\s*=?\s*)\w+`)
	reCollate          = regexp.MustCompile(`(?i)(COLLATE\s*=?\s*)\w+`)
	reTableDDL         = regexp.MustCompile(`(?i)^\s*CREATE\s+(?:TEMPORARY\s+)?TABLE\b`)
	reCreateStmt       = regexp.MustCompile(`(?i)^\s*CREATE\b`)
)

func replaceLiteralSuffix(s string, re *regexp.Regexp, value string, count *int) string {
	return re.ReplaceAllStringFunc(s, func(match string) string {
		parts := re.FindStringSubmatch(match)
		if len(parts) < 2 {
			return match
		}
		*count++
		return parts[1] + value
	})
}

func removeMatches(s string, re *regexp.Regexp, count *int) string {
	return re.ReplaceAllStringFunc(s, func(string) string {
		*count++
		return ""
	})
}

// transformOutsideBackticks applies table-option rewrites only outside quoted
// identifiers. A column literally named `ENGINE=MyISAM` is data, not a table
// option.
func transformOutsideBackticks(s string, transform func(string) string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		start := i
		for i < len(s) && s[i] != '`' {
			i++
		}
		out.WriteString(transform(s[start:i]))
		if i >= len(s) {
			break
		}
		start = i
		i++
		for i < len(s) {
			if s[i] != '`' {
				i++
				continue
			}
			if i+1 < len(s) && s[i+1] == '`' {
				i += 2
				continue
			}
			i++
			break
		}
		out.WriteString(s[start:i])
	}
	return out.String()
}

func validateSQLName(label, value string) error {
	if value == "" {
		return nil
	}
	if !utf8.ValidString(value) || len(value) > 128 {
		return fmt.Errorf("%s must be a valid SQL identifier of at most 128 bytes", label)
	}
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$' || r == '-' {
			continue
		}
		return fmt.Errorf("%s contains unsupported SQL identifier character %q", label, r)
	}
	return nil
}

func validateSQLToken(label, value string) error {
	if value == "" {
		return nil
	}
	first := value[0]
	startsWithLetter := first >= 'A' && first <= 'Z' || first >= 'a' && first <= 'z'
	if len(value) > 64 || !startsWithLetter {
		return fmt.Errorf("%s must begin with an ASCII letter and contain at most 64 characters", label)
	}
	for _, r := range value {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			continue
		}
		return fmt.Errorf("%s contains unsupported SQL token character %q", label, r)
	}
	return nil
}

func validateDumpTransform(t DumpTransform) error {
	for _, item := range []struct {
		label string
		value string
	}{
		{"engine", t.Engine},
		{"charset", t.Charset},
		{"collation", t.Collation},
	} {
		if err := validateSQLToken(item.label, item.value); err != nil {
			return err
		}
	}
	if err := validateSQLName("source database", t.FromDatabase); err != nil {
		return err
	}
	if err := validateSQLName("destination database", t.ToDatabase); err != nil {
		return err
	}
	if (t.FromDatabase == "") != (t.ToDatabase == "") {
		return errors.New("source and destination database must be provided together")
	}
	return nil
}

type dumpLexState struct {
	inBlockComment  bool
	tableDDL        bool
	tableDefinition bool
	depth           int
	quote           byte
	escaped         bool
}

type sqlSegment struct {
	text string
	code bool
}

// splitSQLSegments marks strings and comments as protected data. Backtick
// identifiers deliberately remain code because MySQL dump clauses and database
// qualifiers use them.
func splitSQLSegments(line string, state *dumpLexState) ([]sqlSegment, string, error) {
	segments := make([]sqlSegment, 0, 8)
	var codeOnly strings.Builder
	appendSegment := func(text string, code bool) {
		if text == "" {
			return
		}
		segments = append(segments, sqlSegment{text: text, code: code})
		if code {
			codeOnly.WriteString(text)
		} else {
			for range len(text) {
				codeOnly.WriteByte(' ')
			}
		}
	}

	for i := 0; i < len(line); {
		if state.quote != 0 {
			start := i
			for i < len(line) {
				if state.escaped {
					state.escaped = false
					i++
					continue
				}
				if line[i] == '\\' {
					state.escaped = true
					i++
					continue
				}
				if line[i] == state.quote {
					if i+1 < len(line) && line[i+1] == state.quote {
						i += 2
						continue
					}
					i++
					state.quote = 0
					break
				}
				i++
			}
			appendSegment(line[start:i], false)
			if state.quote != 0 {
				break
			}
			continue
		}
		if state.inBlockComment {
			end := strings.Index(line[i:], "*/")
			if end < 0 {
				appendSegment(line[i:], false)
				break
			}
			end += i + 2
			appendSegment(line[i:end], false)
			state.inBlockComment = false
			i = end
			continue
		}

		start := i
		for i < len(line) {
			if line[i] == '`' {
				end := strings.IndexByte(line[i+1:], '`')
				if end < 0 {
					return nil, "", errors.New("dump cleanup requires single-line backtick identifiers")
				}
				// Doubled backticks close and immediately reopen a quoted span.
				i += end + 2
				continue
			}
			if line[i] == ';' {
				appendSegment(line[start:i+1], true)
				return segments, codeOnly.String(), nil
			}
			if strings.HasPrefix(line[i:], "/*") || strings.HasPrefix(line[i:], "--") || line[i] == '#' || line[i] == '\'' || line[i] == '"' {
				break
			}
			i++
		}
		appendSegment(line[start:i], true)
		if i >= len(line) {
			break
		}
		switch {
		case strings.HasPrefix(line[i:], "/*!"), strings.HasPrefix(line[i:], "/*M!"), strings.HasPrefix(line[i:], "/*m!"):
			return nil, "", errors.New("unsupported executable SQL comment; only standalone session and table key directives can be cleaned")
		case strings.HasPrefix(line[i:], "/*"):
			state.inBlockComment = true
		case strings.HasPrefix(line[i:], "--"), line[i] == '#':
			appendSegment(line[i:], false)
			return segments, codeOnly.String(), nil
		case line[i] == '\'' || line[i] == '"':
			state.quote = line[i]
			state.escaped = false
			appendSegment(line[i:i+1], false)
			i++
			continue
		}
	}
	return segments, codeOnly.String(), nil
}

func transformSQLLine(line string, state *dumpLexState, t DumpTransform, reUse, reQual, reRemaining *regexp.Regexp, count *int) (string, error) {
	if state.quote == 0 && !state.inBlockComment && !state.tableDDL && cleanupDirective(line) {
		if reRemaining != nil && reRemaining.MatchString(line) {
			return "", errors.New("cannot rename a database inside an executable SQL comment")
		}
		return line, nil
	}
	var out strings.Builder
	out.Grow(len(line))
	for line != "" {
		segments, code, err := splitSQLSegments(line, state)
		if err != nil {
			return "", err
		}
		if err := transformSQLSegments(&out, segments, code, state, t, reUse, reQual, reRemaining, count); err != nil {
			return "", err
		}
		line = line[len(code):]
	}
	return out.String(), nil
}

func transformSQLSegments(out *strings.Builder, segments []sqlSegment, codeOnly string, state *dumpLexState, t DumpTransform, reUse, reQual, reRemaining *regexp.Regexp, count *int) error {
	trimmedCode := strings.TrimSpace(codeOnly)
	if unsupportedCleanup.MatchString(trimmedCode) {
		return errors.New("dump cleanup requires plain MySQL statements with default string escapes")
	}
	if !state.tableDDL && reTableDDL.MatchString(trimmedCode) {
		state.tableDDL = true
	}
	createStatement := reCreateStmt.MatchString(trimmedCode)

	for _, segment := range segments {
		text := segment.text
		if segment.code {
			if t.RemoveDefiner && createStatement {
				text = removeMatches(text, reDefinerQuoted, count)
				text = transformOutsideBackticks(text, func(code string) string {
					return removeMatches(code, reDefinerBare, count)
				})
			}
			if state.tableDDL {
				text = transformOutsideBackticks(text, func(code string) string {
					return transformTableOptions(code, state, t, count)
				})
			}
			if reUse != nil {
				text = replaceLiteralSuffix(text, reUse, "`"+t.ToDatabase+"`", count)
				text = reQual.ReplaceAllStringFunc(text, func(string) string {
					*count++
					return "`" + t.ToDatabase + "`."
				})
			}
		}
		if segment.code && t.RemoveDefiner && reRemainingDefiner.MatchString(text) {
			return errors.New("unsupported DEFINER syntax. Use a single CREATE line with a bare or backtick-quoted account")
		}
		if segment.code && reRemaining != nil && reRemaining.MatchString(text) {
			return errors.New("unresolved source database name. Use backtick-quoted names and keep database clauses on one line")
		}
		out.WriteString(text)
	}
	if strings.HasSuffix(codeOnly, ";") {
		state.tableDDL = false
		state.tableDefinition = false
		state.depth = 0
	}
	return nil
}

var (
	unsupportedCleanup = regexp.MustCompile("(?i)^(?:COPY|DELIMITER)\\b")
	cleanupSession     = regexp.MustCompile("(?i)^/\\*![0-9]{5,6}\\s+SET\\s+[^;]+\\*/\\s*;$")
	cleanupKeys        = regexp.MustCompile("(?i)^/\\*![0-9]{5,6}\\s+ALTER\\s+TABLE\\s+(?:[a-z0-9_$]+|\x60(?:[^\x60]|\x60\x60)+\x60)\\s+(?:ENABLE|DISABLE)\\s+KEYS\\s*\\*/\\s*;$")
)

func cleanupDirective(line string) bool {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "/*!") || len(line) > 4096 || strings.Count(line, "*/") != 1 || strings.Count(line, "/*") != 1 {
		return false
	}
	return cleanupSession.MatchString(line) || cleanupKeys.MatchString(line)
}

// Rewrite only table options after the CREATE definition's closing parenthesis.
// Column-level CHARACTER SET, COLLATE and generated expressions are data here.
func transformTableOptions(code string, state *dumpLexState, t DumpTransform, count *int) string {
	for i := 0; i < len(code); i++ {
		switch code[i] {
		case '(':
			state.depth++
			state.tableDefinition = true
		case ')':
			if state.depth > 0 {
				state.depth--
			}
		case ';':
			state.tableDDL = false
			return code
		default:
			if !state.tableDefinition || state.depth > 0 {
				continue
			}
			end := strings.IndexAny(code[i:], "();")
			if end < 0 {
				end = len(code) - i
			}
			options := code[i : i+end]
			if t.DropAutoIncrement {
				options = removeMatches(options, reAutoInc, count)
			}
			if t.Engine != "" {
				options = replaceLiteralSuffix(options, reEngine, t.Engine, count)
			}
			if t.Charset != "" {
				options = replaceLiteralSuffix(options, reCharset, t.Charset, count)
			}
			if t.Collation != "" {
				options = replaceLiteralSuffix(options, reCollate, t.Collation, count)
			}
			return code[:i] + options + code[i+end:]
		}
	}
	return code
}

// TransformDump streams a SQL dump applying cleanup presets with bounded
// logical-line acquisition. Only SQL code is transformed; literals and comments
// are copied byte-for-byte.
func TransformDump(r io.Reader, w io.Writer, t DumpTransform) (DumpTransformSummary, error) {
	return TransformDumpContext(context.Background(), r, w, t)
}

func TransformDumpContext(ctx context.Context, r io.Reader, w io.Writer, t DumpTransform) (DumpTransformSummary, error) {
	if err := validateDumpTransform(t); err != nil {
		return DumpTransformSummary{}, err
	}
	br := bufio.NewReaderSize(r, 256<<10)
	cw := &countWriter{w: w}
	bw := bufio.NewWriterSize(cw, 256<<10)
	var in int64
	count := 0
	var lex dumpLexState

	// Per-call database-rename regexes (FromDatabase escaped).
	var reUse, reQual, reRemaining *regexp.Regexp
	if t.FromDatabase != "" && t.ToDatabase != "" {
		q := regexp.QuoteMeta(t.FromDatabase)
		if !strings.EqualFold(t.FromDatabase, t.ToDatabase) {
			reRemaining = regexp.MustCompile("(?i)(^|[^a-z0-9_$])" + q + "([^a-z0-9_$]|$)")
		}
		reUse = regexp.MustCompile(`(?i)(USE\s+|CREATE\s+DATABASE\s+(?:IF\s+NOT\s+EXISTS\s+)?|DROP\s+DATABASE\s+(?:IF\s+EXISTS\s+)?)` + "`" + q + "`")
		reQual = regexp.MustCompile("`" + q + "`\\.")
	}

	for {
		lineBytes, err := readBoundedSQLLine(ctx, br, maxSQLLogicalLineBytes)
		line := string(lineBytes)
		in += int64(len(line))
		if line != "" {
			if !utf8.ValidString(line) || strings.ContainsRune(line, 0) || strings.Contains(strings.TrimSuffix(line, "\r\n"), "\r") {
				return DumpTransformSummary{}, errors.New("dump cleanup requires UTF-8 text and LF or CRLF endings")
			}
			if in == int64(len(line)) && strings.HasPrefix(line, "\ufeff") {
				if _, err := bw.WriteString("\ufeff"); err != nil {
					return DumpTransformSummary{}, err
				}
				line = strings.TrimPrefix(line, "\ufeff")
			}
			if lex.quote == 0 && !lex.inBlockComment {
				trimmed := strings.ToUpper(strings.TrimSpace(line))
				if strings.HasPrefix(trimmed, "COPY ") || strings.HasPrefix(trimmed, "DELIMITER ") || strings.Contains(trimmed, "NO_BACKSLASH_ESCAPES") {
					return DumpTransformSummary{}, errors.New("dump cleanup requires plain MySQL statements with default string escapes")
				}
			}
			updated, transformErr := transformSQLLine(line, &lex, t, reUse, reQual, reRemaining, &count)
			if transformErr != nil {
				return DumpTransformSummary{}, fmt.Errorf("cleanup at byte %d: %w", in-int64(len(line)), transformErr)
			}
			line = updated
			if _, werr := bw.WriteString(line); werr != nil {
				return DumpTransformSummary{}, werr
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return DumpTransformSummary{}, err
		}
	}
	if lex.quote != 0 || lex.inBlockComment {
		return DumpTransformSummary{}, errors.New("truncated dump string or comment")
	}
	if err := bw.Flush(); err != nil {
		return DumpTransformSummary{}, err
	}
	return DumpTransformSummary{BytesIn: in, BytesOut: cw.n, Replacements: count}, nil
}

// --- CSV column tools ---

// ProjectCSV rewrites a CSV/TSV keeping only the named columns, in the given
// order. Streaming. Returns the number of data rows written.
func ProjectCSV(r io.Reader, w io.Writer, comma rune, keep []string) (int64, error) {
	cr, err := csv.NewTableReader(r, comma)
	if err != nil {
		return 0, err
	}
	header, err := cr.Read()
	if err == io.EOF {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(keep) == 0 {
		return 0, errors.New("select at least one column")
	}
	pos, err := namedCSVColumns(header)
	if err != nil {
		return 0, err
	}
	seen := map[int]bool{}
	idx := make([]int, 0, len(keep))
	for _, name := range keep {
		i, ok := pos[strings.TrimSpace(name)]
		if !ok {
			return 0, &columnError{name}
		}
		if seen[i] {
			return 0, fmt.Errorf("column %q selected twice", name)
		}
		seen[i] = true
		idx = append(idx, i)
	}
	cw := csv.NewRecordWriter(w, comma)
	if err := cw.Write(keep); err != nil {
		return 0, err
	}
	var rows int64
	out := make([]string, len(idx))
	for {
		rec, e := cr.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return rows, fmt.Errorf("read CSV data record %d: %w", rows+1, e)
		}
		for j, i := range idx {
			out[j] = rec[i]
		}
		if err := cw.Write(out); err != nil {
			return rows, err
		}
		rows++
	}
	cw.Flush()
	return rows, cw.Error()
}

// AddCSVColumn appends a constant-valued column to every row of a CSV/TSV.
func AddCSVColumn(r io.Reader, w io.Writer, comma rune, name, value string) (int64, error) {
	if !utf8.ValidString(name) || !utf8.ValidString(value) {
		return 0, errors.New("column name and value must be UTF-8")
	}
	cr, err := csv.NewTableReader(r, comma)
	if err != nil {
		return 0, err
	}
	header, err := cr.Read()
	if err == io.EOF {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	columns, err := namedCSVColumns(header)
	if err != nil {
		return 0, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("column name is required")
	}
	if _, exists := columns[name]; exists {
		return 0, fmt.Errorf("column %q already exists", name)
	}
	if len(header) >= csv.MaxCSVFieldsPerRecord {
		return 0, errors.New("output exceeds the CSV field limit")
	}
	cw := csv.NewRecordWriter(w, comma)
	if err := cw.Write(append(append([]string{}, header...), name)); err != nil {
		return 0, err
	}
	var rows int64
	for {
		rec, e := cr.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return rows, fmt.Errorf("read CSV data record %d: %w", rows+1, e)
		}
		if err := cw.Write(append(rec, value)); err != nil {
			return rows, err
		}
		rows++
	}
	cw.Flush()
	return rows, cw.Error()
}

// A name-based operation cannot select one of several indistinguishable
// columns safely. Use the same trimming policy as the schema preview.
func namedCSVColumns(header []string) (map[string]int, error) {
	columns := make(map[string]int, len(header))
	for i, raw := range header {
		name := strings.TrimSpace(raw)
		if name == "" {
			return nil, fmt.Errorf("column %d has no name", i+1)
		}
		if _, exists := columns[name]; exists {
			return nil, fmt.Errorf("ambiguous duplicate column %q", name)
		}
		columns[name] = i
	}
	return columns, nil
}

type columnError struct{ name string }

func (e *columnError) Error() string { return "column not found: " + e.name }
