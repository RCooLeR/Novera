package csv

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
)

func normalizeSQLConvertOptions(opts SQLConvertOptions) (SQLConvertOptions, error) {
	if err := validateSQLTransformConfig(opts); err != nil {
		return opts, err
	}
	if opts.Delimiter == 0 {
		opts.Delimiter = ','
	}
	if !validProjectDelimiter(opts.Delimiter) {
		return opts, fmt.Errorf("invalid delimiter %q", opts.Delimiter)
	}
	if err := validateSQLIdentifierByteLength("table name", opts.TableName); err != nil {
		return opts, err
	}
	opts.TableName = strings.TrimSpace(opts.TableName)
	if opts.TableName == "" {
		return opts, errors.New("table name is required")
	}
	if opts.InsertBatchSize < 0 {
		return opts, fmt.Errorf("SQL insert batch size %d is negative", opts.InsertBatchSize)
	}
	if opts.InsertBatchSize == 0 {
		opts.InsertBatchSize = DefaultSQLInsertBatchSize
	}
	if opts.InsertBatchSize > MaxSQLInsertBatchSize {
		return opts, fmt.Errorf("SQL insert batch size %d exceeds maximum %d", opts.InsertBatchSize, MaxSQLInsertBatchSize)
	}
	if opts.MaxBatchBytes < 0 {
		return opts, fmt.Errorf("SQL insert batch byte limit %d is negative", opts.MaxBatchBytes)
	}
	if opts.MaxBatchBytes == 0 {
		opts.MaxBatchBytes = MaxSQLInsertBatchBytes
	}
	if opts.MaxBatchBytes > MaxSQLInsertBatchBytes {
		return opts, fmt.Errorf("SQL insert batch byte limit %d exceeds application maximum %d", opts.MaxBatchBytes, MaxSQLInsertBatchBytes)
	}
	if opts.TargetBatchBytes < 0 || opts.TargetBatchBytes > MaxSQLInsertBatchBytes {
		return opts, errors.New("SQL insert batch target is outside the application byte limits")
	}
	if opts.TargetBatchBytes == 0 {
		opts.TargetBatchBytes = min(DefaultSQLInsertBatchTargetBytes, opts.MaxBatchBytes)
	}
	if opts.InsertMode == "" {
		opts.InsertMode = SQLInsertModeInsert
	}
	switch opts.InsertMode {
	case SQLInsertModeInsert, SQLInsertModeInsertIgnore, SQLInsertModeReplace:
	default:
		return opts, fmt.Errorf("unsupported SQL insert mode %q", opts.InsertMode)
	}
	if opts.Dialect == "" {
		opts.Dialect = SQLDialectMySQL
	}
	if opts.Dialect != SQLDialectMySQL {
		return opts, fmt.Errorf("unsupported SQL dialect %q; current CSV conversion emits MySQL-compatible SQL", opts.Dialect)
	}
	if opts.OnInvalidValue == "" {
		opts.OnInvalidValue = InvalidValueFail
	}
	switch opts.OnInvalidValue {
	case InvalidValueFail, InvalidValueSkipRow, InvalidValueReplace:
	default:
		return opts, fmt.Errorf("unsupported invalid-value policy %q", opts.OnInvalidValue)
	}
	if opts.MaxFieldBytes < 0 {
		return opts, fmt.Errorf("SQL field byte limit %d is negative", opts.MaxFieldBytes)
	}
	if opts.MaxFieldBytes == 0 {
		opts.MaxFieldBytes = DefaultSQLMaxFieldBytes
	}
	limit, err := normalizeLogicalRecordLimit(opts.MaxRecordBytes)
	if err != nil {
		return opts, err
	}
	opts.MaxRecordBytes = limit
	for i, column := range opts.Columns {
		if err := validateSQLIdentifierByteLength(fmt.Sprintf("column %d", i+1), column); err != nil {
			return opts, err
		}
	}
	opts.Columns = normalizeSQLColumnNames(opts.Columns)
	if err := validateSQLIdentifier("table name", opts.TableName); err != nil {
		return opts, err
	}
	if err := validateSQLIdentifiers("column", opts.Columns); err != nil {
		return opts, err
	}
	normalizedTypes, err := normalizeSQLColumnTypes(opts.ColumnTypes)
	if err != nil {
		return opts, err
	}
	opts.ColumnTypes = normalizedTypes
	if len(opts.Columns) > 0 && len(opts.ColumnTypes) > 0 && len(opts.ColumnTypes) != len(opts.Columns) {
		return opts, fmt.Errorf("column type mapping has %d types, expected %d", len(opts.ColumnTypes), len(opts.Columns))
	}
	if len(opts.Columns) > 0 && len(opts.SourceColumns) > 0 && len(opts.SourceColumns) != len(opts.Columns) {
		return opts, fmt.Errorf("source-column mapping has %d positions, expected %d", len(opts.SourceColumns), len(opts.Columns))
	}
	return opts, nil
}

// validateSQLTransformConfig rejects hostile collection shapes and aggregate
// string state before normalization allocates copied slices or lookup maps.
func validateSQLTransformConfig(opts SQLConvertOptions) error {
	if err := validateTransformColumnMappingCount("CSV-to-SQL columns", len(opts.Columns), false); err != nil {
		return err
	}
	if err := validateTransformColumnMappingCount("CSV-to-SQL column types", len(opts.ColumnTypes), false); err != nil {
		return err
	}
	if err := validateTransformColumnMappingCount("CSV-to-SQL source columns", len(opts.SourceColumns), false); err != nil {
		return err
	}
	if err := validateTransformColumnMappingCount("CSV-to-SQL null sentinels", len(opts.NullValues), false); err != nil {
		return err
	}
	if err := validateDistinctNonNegativeIndexes("source column", opts.SourceColumns); err != nil {
		return err
	}

	configStringBytes := 0
	for _, value := range []string{
		opts.TableName,
		string(opts.Dialect),
		string(opts.InsertMode),
		string(opts.OnInvalidValue),
	} {
		if err := addTransformConfigString(&configStringBytes, "CSV-to-SQL", value); err != nil {
			return err
		}
	}
	for _, values := range [][]string{opts.Columns, opts.ColumnTypes, opts.NullValues} {
		for _, value := range values {
			if err := addTransformConfigString(&configStringBytes, "CSV-to-SQL", value); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateSQLConvertOptions validates public configuration without opening an
// input, output, or save dialog.
func ValidateSQLConvertOptions(opts SQLConvertOptions) error {
	_, err := normalizeSQLConvertOptions(opts)
	return err
}

func normalizeSQLColumnNames(columns []string) []string {
	bases := make([]string, len(columns))
	remaining := make(map[string]int, len(columns))
	for i, column := range columns {
		column = strings.TrimSpace(column)
		if column == "" {
			column = fmt.Sprintf("column_%d", i+1)
		}
		bases[i] = column
		remaining[foldSQLIdentifier(column)]++
	}

	normalized := make([]string, len(columns))
	used := make(map[string]struct{}, len(columns))
	nextSuffix := make(map[string]int, len(columns))
	for i, base := range bases {
		baseKey := foldSQLIdentifier(base)
		remaining[baseKey]--
		candidate := base
		candidateKey := baseKey
		if _, exists := used[candidateKey]; exists {
			suffix := nextSuffix[baseKey]
			if suffix < 2 {
				suffix = 2
			}
			for {
				candidate = sqlIdentifierWithSuffix(base, suffix)
				candidateKey = foldSQLIdentifier(candidate)
				suffix++
				_, alreadyUsed := used[candidateKey]
				if !alreadyUsed && remaining[candidateKey] == 0 {
					break
				}
			}
			nextSuffix[baseKey] = suffix
		}
		used[candidateKey] = struct{}{}
		normalized[i] = candidate
	}
	return normalized
}

func foldSQLIdentifier(identifier string) string {
	return cases.Fold().String(identifier)
}

func sqlIdentifierWithSuffix(base string, sequence int) string {
	suffix := fmt.Sprintf("_%d", sequence)
	baseRunes := []rune(base)
	maxBaseRunes := MaxSQLIdentifierRunes - utf8.RuneCountInString(suffix)
	if maxBaseRunes > 0 && len(baseRunes) > maxBaseRunes {
		base = string(baseRunes[:maxBaseRunes])
	}
	return base + suffix
}

func makeSQLNullSet(values []string) map[string]struct{} {
	nulls := make(map[string]struct{}, len(values))
	for _, value := range values {
		nulls[value] = struct{}{}
	}
	return nulls
}

func normalizeSQLColumnTypes(types []string) ([]string, error) {
	if len(types) == 0 {
		return nil, nil
	}
	normalized := make([]string, len(types))
	for i, columnType := range types {
		switch strings.ToUpper(strings.TrimSpace(columnType)) {
		case SQLTypeBigInt:
			normalized[i] = SQLTypeBigInt
		case SQLTypeDouble:
			normalized[i] = SQLTypeDouble
		case SQLTypeBoolean:
			normalized[i] = SQLTypeBoolean
		case SQLTypeText:
			normalized[i] = SQLTypeText
		default:
			return nil, fmt.Errorf("invalid SQL column type %q at position %d", columnType, i)
		}
	}
	return normalized, nil
}

func resolveSQLColumnTypes(types []string, columns int) ([]string, error) {
	if len(types) == 0 {
		resolved := make([]string, columns)
		for i := range resolved {
			resolved[i] = SQLTypeText
		}
		return resolved, nil
	}
	if len(types) != columns {
		return nil, fmt.Errorf("column type mapping has %d types, expected %d", len(types), columns)
	}
	return append([]string(nil), types...), nil
}

// errInvalidSQLValue marks a field that can't be emitted safely; the policy
// decides whether that fails the job, skips the row, or sanitizes the value.
var errInvalidSQLValue = errors.New("field contains an unsafe byte")

// Shorten inferred names before duplicate suffixes are assigned. User-supplied
// mappings and table names must still pass the original strict validation.
func shortenMySQLHeaders(header []string) {
	for i, name := range header {
		name = strings.TrimSpace(name)
		count := 0
		for offset := range name {
			if count == MaxSQLIdentifierRunes {
				header[i] = name[:offset]
				break
			}
			count++
		}
	}
}
