package csv

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// sqlValuesTuple builds the VALUES tuple for a record. Under InvalidValueSkipRow
// it returns skip=true when any field is unsafe; under InvalidValueReplace it
// returns sanitized=true when any field was repaired; otherwise an unsafe field
// is a fatal error.
func sqlValuesTuple(record []string, nulls map[string]struct{}, columnTypes []string, policy InvalidValuePolicy) (tuple string, skip bool, sanitized bool, err error) {
	if len(record) != len(columnTypes) {
		return "", false, false, fmt.Errorf("record has %d fields but type mapping has %d", len(record), len(columnTypes))
	}
	values := make([]string, len(record))
	for i, value := range record {
		if _, ok := nulls[value]; ok {
			values[i] = "NULL"
			continue
		}
		if columnTypes[i] == SQLTypeBigInt {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || strconv.FormatInt(n, 10) != value {
				return "", false, false, fmt.Errorf("field %d is not a canonical signed BIGINT; choose TEXT to preserve the original", i+1)
			}
		}
		if columnTypes[i] == SQLTypeDouble {
			n, err := strconv.ParseFloat(value, 64)
			if _, ok := parseDecimal(value); !ok || err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return "", false, false, fmt.Errorf("field %d is not a finite decimal number", i+1)
			}
		}
		if columnTypes[i] == SQLTypeBoolean {
			// Byte-repair policies do not authorize semantic type coercion.
			literal, boolErr := mysqlBooleanLiteral(value)
			if boolErr != nil {
				return "", false, false, fmt.Errorf("field %d: %w", i+1, boolErr)
			}
			values[i] = literal
			continue
		}
		quoted, repaired, qerr := quoteSQLValue(value, policy)
		if qerr != nil {
			if policy == InvalidValueSkipRow {
				return "", true, false, nil
			}
			return "", false, false, fmt.Errorf("field %d: %w", i+1, qerr)
		}
		sanitized = sanitized || repaired
		values[i] = quoted
	}
	return "(" + strings.Join(values, ", ") + ")", false, sanitized, nil
}

func mysqlBooleanLiteral(value string) (string, error) {
	switch {
	case value == "1", strings.EqualFold(value, "true"):
		return "1", nil
	case value == "0", strings.EqualFold(value, "false"):
		return "0", nil
	default:
		return "", fmt.Errorf("value %q is not a MySQL BOOLEAN; expected true, false, 1, 0, or an exact configured NULL token", value)
	}
}

func validateSQLRecordFieldSizes(record []string, maxFieldBytes int64) error {
	if maxFieldBytes <= 0 {
		return nil
	}
	for i, value := range record {
		if int64(len(value)) > maxFieldBytes {
			return fmt.Errorf("field %d is %d bytes, exceeding max field size %d", i+1, len(value), maxFieldBytes)
		}
	}
	return nil
}

func sqlInsertBatchHeader(mode SQLInsertMode, table string, columns []string) (string, error) {
	if len(columns) == 0 {
		return "", errors.New("columns are required for SQL INSERT")
	}
	verb, err := sqlInsertVerb(mode)
	if err != nil {
		return "", err
	}
	quotedColumns := make([]string, len(columns))
	for i, column := range columns {
		quoted, err := quoteSQLIdentifier(column)
		if err != nil {
			return "", err
		}
		quotedColumns[i] = quoted
	}
	quotedTable, err := quoteSQLIdentifier(table)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s (%s) VALUES\n  ", verb, quotedTable, strings.Join(quotedColumns, ", ")), nil
}

func writeSQLInsertBatch(w io.Writer, header string, tuples []string) error {
	if len(tuples) == 0 {
		return nil
	}
	if w == nil {
		return errors.New("SQL INSERT writer is required")
	}
	if err := writeFullSQLString(w, header); err != nil {
		return err
	}
	for i, tuple := range tuples {
		if i > 0 {
			if err := writeFullSQLString(w, sqlInsertTupleSeparator); err != nil {
				return err
			}
		}
		if err := writeFullSQLString(w, tuple); err != nil {
			return err
		}
	}
	return writeFullSQLString(w, sqlInsertTerminator)
}

func writeFullSQLString(w io.Writer, value string) error {
	for len(value) > 0 {
		n, err := io.WriteString(w, value)
		if n < 0 || n > len(value) {
			return fmt.Errorf("SQL writer returned invalid byte count %d for %d bytes", n, len(value))
		}
		value = value[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func sqlInsertVerb(mode SQLInsertMode) (string, error) {
	switch mode {
	case SQLInsertModeInsert:
		return "INSERT INTO", nil
	case SQLInsertModeInsertIgnore:
		return "INSERT IGNORE INTO", nil
	case SQLInsertModeReplace:
		return "REPLACE INTO", nil
	default:
		return "", fmt.Errorf("unsupported SQL insert mode %q", mode)
	}
}

func writeSQLCreateTable(w io.Writer, table string, columns []string, types []string, utf8Text bool) error {
	if len(columns) == 0 {
		return errors.New("columns are required for CREATE TABLE")
	}
	if len(types) != len(columns) {
		return fmt.Errorf("column type mapping has %d types, expected %d", len(types), len(columns))
	}
	lines := make([]string, len(columns))
	for i, column := range columns {
		quoted, err := quoteSQLIdentifier(column)
		if err != nil {
			return err
		}
		typ := types[i]
		if utf8Text && typ == SQLTypeText {
			typ = "LONGTEXT"
		}
		lines[i] = fmt.Sprintf("  %s %s", quoted, typ)
	}
	quotedTable, err := quoteSQLIdentifier(table)
	if err != nil {
		return err
	}
	charset := ""
	if utf8Text {
		charset = " DEFAULT CHARACTER SET utf8mb4"
	}
	_, err = fmt.Fprintf(w, "CREATE TABLE IF NOT EXISTS %s (\n%s\n)%s;\n", quotedTable, strings.Join(lines, ",\n"), charset)
	return err
}

type inferredSQLSchema struct {
	columns []string
	types   []string
}

func inferSQLSchema(input io.Reader, opts SQLConvertOptions) (inferredSQLSchema, error) {
	report, err := InferSchema(input, SchemaOptions{
		Delimiter:      opts.Delimiter,
		HasHeader:      opts.HasHeader,
		NullValues:     opts.NullValues,
		MaxRecordBytes: opts.MaxRecordBytes,
	})
	if err != nil {
		return inferredSQLSchema{}, err
	}
	if err := validateInferredSQLSchemaColumns(report.Columns); err != nil {
		return inferredSQLSchema{}, err
	}
	columns, types := schemaColumnsForSQL(report.Columns)
	return inferredSQLSchema{columns: columns, types: types}, nil
}

func quoteSQLIdentifier(identifier string) (string, error) {
	if err := validateSQLIdentifier("SQL identifier", identifier); err != nil {
		return "", err
	}
	return "`" + strings.ReplaceAll(identifier, "`", "``") + "`", nil
}

// quoteSQLString quotes a value, failing on any unsafe byte (the strict default).
func quoteSQLString(value string) (string, error) {
	out, _, err := quoteSQLValue(value, InvalidValueFail)
	return out, err
}

// quoteSQLValue emits a MySQL value without depending on
// NO_BACKSLASH_ESCAPES or the importing connection character set. Printable
// ASCII uses apostrophe doubling. Backslashes, supported controls, and
// non-ASCII UTF-8 use an ASCII-only hex literal with explicit utf8mb4 decoding.
func quoteSQLValue(value string, policy InvalidValuePolicy) (out string, sanitized bool, err error) {
	var b strings.Builder
	b.Grow(len(value))
	requiresHex := false
	for i := 0; i < len(value); {
		r, size := utf8.DecodeRuneInString(value[i:])
		if r == utf8.RuneError && size == 1 {
			if policy == InvalidValueReplace {
				b.WriteRune('\uFFFD')
				sanitized = true
				requiresHex = true
				i++
				continue
			}
			return "", false, fmt.Errorf("invalid UTF-8 byte 0x%02X cannot be emitted safely: %w", value[i], errInvalidSQLValue)
		}
		switch r {
		case 0, '\b', '\t', '\n', '\r', 0x1A, '\\':
			requiresHex = true
			b.WriteString(value[i : i+size])
		default:
			if r < 0x20 || r == 0x7F {
				if policy == InvalidValueReplace {
					b.WriteRune('\uFFFD')
					sanitized = true
					requiresHex = true
					i += size
					continue
				}
				return "", false, fmt.Errorf("control character U+%04X cannot be emitted safely: %w", r, errInvalidSQLValue)
			}
			if r > 0x7F {
				requiresHex = true
			}
			b.WriteString(value[i : i+size])
		}
		i += size
	}
	normalized := b.String()
	if requiresHex {
		return fmt.Sprintf("CONVERT(X'%X' USING utf8mb4)", []byte(normalized)), sanitized, nil
	}
	return "'" + strings.ReplaceAll(normalized, "'", "''") + "'", sanitized, nil
}

// ValidateMySQLNames applies the same identifier checks to both export paths.
// Column names here have already been resolved from the source headers.
func ValidateMySQLNames(table string, columns []string) error {
	if err := validateSQLIdentifier("table name", table); err != nil {
		return err
	}
	return validateSQLIdentifiers("column", columns)
}

func validateSQLIdentifiers(label string, identifiers []string) error {
	seen := make(map[string]int, len(identifiers))
	for i, identifier := range identifiers {
		if err := validateSQLIdentifier(fmt.Sprintf("%s %d", label, i+1), identifier); err != nil {
			return err
		}
		key := foldSQLIdentifier(identifier)
		if previous, exists := seen[key]; exists {
			return fmt.Errorf("%s %d duplicates %s %d under MySQL case-insensitive identifier rules", label, i+1, label, previous+1)
		}
		seen[key] = i
	}
	return nil
}

func validateSQLIdentifier(label, identifier string) error {
	if err := validateSQLIdentifierByteLength(label, identifier); err != nil {
		return err
	}
	if !utf8.ValidString(identifier) {
		return fmt.Errorf("%s contains invalid UTF-8", label)
	}
	if strings.TrimSpace(identifier) == "" {
		return fmt.Errorf("%s is required", label)
	}
	if runes := utf8.RuneCountInString(identifier); runes > MaxSQLIdentifierRunes {
		return fmt.Errorf("%s is %d characters; MySQL identifiers are limited to %d", label, runes, MaxSQLIdentifierRunes)
	}
	for _, r := range identifier {
		if r == 0 || r < 0x20 || r == 0x7F {
			return fmt.Errorf("%s contains unsupported control character U+%04X", label, r)
		}
	}
	return nil
}

func validateSQLIdentifierByteLength(label, identifier string) error {
	if len(identifier) > MaxSQLIdentifierBytes {
		return fmt.Errorf("%s exceeds the %d-byte SQL identifier input limit", label, MaxSQLIdentifierBytes)
	}
	return nil
}

func validateSQLSourceColumnRange(sourceColumns []int, inputColumns int) error {
	for position, sourceColumn := range sourceColumns {
		if sourceColumn >= inputColumns {
			return fmt.Errorf("source column %d at position %d is out of range for a %d-field input record", sourceColumn, position, inputColumns)
		}
	}
	return nil
}

func validateCSVSourceFile(path string, input *os.File, expected os.FileInfo) error {
	if input == nil || expected == nil {
		return errors.New("opened CSV source identity is required")
	}
	opened, err := input.Stat()
	if err != nil {
		return fmt.Errorf("inspect opened CSV source: %w", err)
	}
	current, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect CSV source path: %w", err)
	}
	if !opened.Mode().IsRegular() || !current.Mode().IsRegular() ||
		!os.SameFile(expected, opened) || !os.SameFile(opened, current) ||
		opened.Size() != expected.Size() || !opened.ModTime().Equal(expected.ModTime()) {
		return errors.New("CSV source changed during conversion")
	}
	return nil
}
