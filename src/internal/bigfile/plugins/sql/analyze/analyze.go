package analyze

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"

	sqldelimiter "novera/internal/bigfile/plugins/sql/delimiter"
	"novera/internal/bigfile/regularfile"
)

type ReaderAtSize interface {
	io.ReaderAt
	Size() int64
}

type Progress struct {
	BytesProcessed int64
	BytesTotal     int64
}

type Table struct {
	// Name is the stable display and selection identity. Unqualified tables keep
	// their table name. Qualified tables use an unambiguous, escaped
	// `database`.`table` spelling so two databases cannot collapse in service
	// DTOs that historically exposed only this field.
	Name         string
	Database     string
	TableName    string
	CreateOffset int64
	InsertOffset int64
	// Regions contains every recognized CREATE/INSERT/REPLACE-led block for
	// this identity. Each region ends immediately after its own lexically
	// top-level semicolon; unsupported compound statements fail analysis rather
	// than borrowing a later boundary. Consumers must use these regions instead
	// of treating the first/last offsets as one contiguous range.
	Regions []Region
}

type RegionKind string

const (
	RegionCreate  RegionKind = "create"
	RegionInsert  RegionKind = "insert"
	RegionReplace RegionKind = "replace"
)

type Region struct {
	Kind        RegionKind
	StartOffset int64
	EndOffset   int64
}

type Summary struct {
	Tables            []Table
	CreateTables      int
	InsertTables      int
	DefinerCount      int
	Charsets          map[string]int
	Collations        map[string]int
	MysqldumpHeader   bool
	ExternalDDL       bool
	OtherDML          DataChanges
	CaseVariants      [2]string
	QualifierVariants [2]string
}

type Options struct {
	ChunkSize int
	Progress  func(Progress)
}

const (
	// DefaultChunkBytes bounds each of the raw and masked working windows,
	// excluding the fixed lookahead. Explicit larger reads remain supported.
	DefaultChunkBytes = 1024 * 1024
	// MaxChunkBytes prevents a caller-controlled allocation from defeating the
	// analyzer's bounded-memory contract.
	MaxChunkBytes = 16 * 1024 * 1024
	// MaxTableCount bounds retained table names and offsets. Repeated
	// observations of an existing table do not consume additional slots.
	MaxTableCount = 10_000
	// MaxRegionCount bounds retained CREATE/INSERT/REPLACE block metadata.
	// Repeated statements for one table therefore remain memory-bounded too.
	MaxRegionCount = 1_000_000
	// MaxDistinctCharsetNames bounds distinct normalized charset names retained
	// in a Summary. Occurrence counts for already-known names remain exact.
	MaxDistinctCharsetNames = 256
	// MaxDistinctCollationNames bounds distinct normalized collation names
	// retained in a Summary. MySQL's ordinary built-in set is well below this.
	MaxDistinctCollationNames = 2_048
	// MaxIdentifierBytes bounds every table, database qualifier, charset, and
	// collation identifier accepted into analysis metadata.
	MaxIdentifierBytes = 1_024
)

// LimitKind classifies a hard analysis limit without requiring callers to
// parse an error string.
type LimitKind string

const (
	LimitChunkBytes      LimitKind = "chunk-bytes"
	LimitTables          LimitKind = "tables"
	LimitRegions         LimitKind = "regions"
	LimitCharsetNames    LimitKind = "charset-names"
	LimitCollationNames  LimitKind = "collation-names"
	LimitIdentifierBytes LimitKind = "identifier-bytes"
)

var (
	// ErrLimitExceeded is matched by every controlled hard-limit failure.
	ErrLimitExceeded = errors.New("SQL analysis limit exceeded")
	// ErrInvalidOptions reports an invalid option before the analyzer reads the
	// source or allocates its streaming buffers.
	ErrInvalidOptions = errors.New("invalid SQL analysis options")
	// ErrUnsupportedDelimiter prevents cache consumers from treating offsets
	// derived with ordinary semicolon boundaries as safe for a routine dump
	// whose mysql-client DELIMITER commands change those boundaries.
	ErrUnsupportedDelimiter = sqldelimiter.ErrUnsupported
	// ErrUnterminatedStatement prevents extraction from guessing an end offset
	// for a recognized CREATE/INSERT/REPLACE statement that has no top-level
	// semicolon in the source.
	ErrUnterminatedStatement = errors.New("recognized SQL statement has no top-level semicolon")
	// ErrAmbiguousStatement prevents malformed or unsupported nesting from
	// assigning one semicolon to multiple recognized table statements.
	ErrAmbiguousStatement = errors.New("recognized SQL statement boundaries are ambiguous")
	// ErrUnsupportedCompoundStatement rejects stored routines, triggers, rules,
	// anonymous procedural blocks, client-managed COPY payloads, and PostgreSQL
	// dollar-quoted bodies whose internal semicolons are not safe extraction
	// boundaries for this deliberately small streaming analyzer.
	ErrUnsupportedCompoundStatement = errors.New("compound SQL body or client-managed COPY payload is not supported by table analysis")
	// ErrUnsupportedLexicalConstruct rejects dialect syntax that this analyzer
	// cannot mask without risking phantom or incomplete extraction offsets.
	ErrUnsupportedLexicalConstruct = errors.New("unsupported SQL dialect quoting or comment construct")
	// ErrUnresolvedStatementPrefix reports statement-leading INSERT/REPLACE
	// syntax that is outside the bounded analyzer grammar, including otherwise
	// supported prefixes that outgrow its fixed lookahead. Returning an empty
	// Summary is safer than silently omitting an extraction region.
	ErrUnresolvedStatementPrefix = errors.New("recognized SQL table statement prefix is unresolved by the bounded analyzer grammar")
	// ErrInvalidIdentifierEncoding prevents invalid source bytes from becoming
	// replacement-normalized JSON names that can collide or become unselectable.
	ErrInvalidIdentifierEncoding = errors.New("SQL identifier is not valid UTF-8")
)

// LimitError reports the first hard limit that analysis would exceed. Analyze
// returns an empty Summary with this error; partial metadata is never returned.
type LimitError struct {
	Kind     LimitKind
	Limit    int
	Observed int
}

func (e *LimitError) Error() string {
	if e == nil {
		return ErrLimitExceeded.Error()
	}
	return fmt.Sprintf("%s: %s observed %d, limit %d", ErrLimitExceeded, e.Kind, e.Observed, e.Limit)
}

func (e *LimitError) Unwrap() error { return ErrLimitExceeded }

// sqlIdent matches one identifier: a backtick- or double-quote-delimited name
// (with doubled delimiter escapes, so it may contain dots/spaces) or a bare run
// of identifier bytes (no '.', so a db-qualified name splits into segments).
const sqlIdent = "(?:\"(?:\"\"|[^\"])*\"|`(?:``|[^`])*`|[A-Za-z0-9_$\\-\\p{L}\\p{N}\\p{M}]+)"

var (
	// CREATE TABLE [`db`.]`tbl` — capture the TABLE segment, not the database.
	definerIdent  = "(?:\"(?:\"\"|[^\"])*\"|`(?:``|[^`])*`|[^`\"\\s@]+)"
	definerClause = "DEFINER\\s*=\\s*" + definerIdent + "\\s*@\\s*" + definerIdent
	createTableRe = regexp.MustCompile("(?i)CREATE(?:\\s+" + definerClause + ")?\\s+(?:TEMPORARY\\s+)?TABLE(?:\\s+IF\\s+NOT\\s+EXISTS)?\\s+(?:(" + sqlIdent + ")\\s*\\.\\s*)?(" + sqlIdent + ")")
	definerRe     = regexp.MustCompile("(?i)" + definerClause)
	charsetRe     = regexp.MustCompile("(?i)(?:DEFAULT\\s+)?(?:CHARSET|CHARACTER\\s+SET)\\s*=?\\s*(" + sqlIdent + ")")
	collationRe   = regexp.MustCompile("(?i)COLLATE\\s*=?\\s*(" + sqlIdent + ")")
	mysqldumpRe   = regexp.MustCompile(`(?i)mysqldump|mysql\s+dump`)
)

const analyzerCarrySize = 16 * 1024

func AnalyzeFile(ctx context.Context, path string, opts Options) (Summary, error) {
	var err error
	opts, err = normalizeOptions(opts)
	if err != nil {
		return Summary{}, err
	}
	if ctx == nil {
		return Summary{}, fmt.Errorf("%w: context is nil", ErrInvalidOptions)
	}
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	f, err := regularfile.Open(path)
	if err != nil {
		return Summary{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Summary{}, err
	}
	return Analyze(ctx, fileReaderAtSize{File: f, size: st.Size()}, opts)
}

type fileReaderAtSize struct {
	*os.File
	size int64
}

func (f fileReaderAtSize) Size() int64 {
	return f.size
}

type tableIdentity struct {
	database string
	table    string
}

func Analyze(ctx context.Context, r ReaderAtSize, opts Options) (Summary, error) {
	var err error
	opts, err = normalizeOptions(opts)
	if err != nil {
		return Summary{}, err
	}
	if ctx == nil {
		return Summary{}, fmt.Errorf("%w: context is nil", ErrInvalidOptions)
	}
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	if r == nil {
		return Summary{}, fmt.Errorf("%w: source is nil", ErrInvalidOptions)
	}
	total := r.Size()
	if total < 0 {
		return Summary{}, fmt.Errorf("%w: source size %d is negative", ErrInvalidOptions, total)
	}
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	summary := Summary{
		Charsets:   make(map[string]int),
		Collations: make(map[string]int),
	}
	if total == 0 {
		return summary, nil
	}
	bufferBytes := opts.ChunkSize
	if total < int64(bufferBytes) {
		bufferBytes = int(total)
	}
	// Read after the retained lookahead so raw offsets and masked bytes stay
	// aligned without a second chunk-sized input allocation.
	window := make([]byte, 0, bufferBytes+analyzerCarrySize)
	scratch := make([]byte, 0, bufferBytes+analyzerCarrySize)
	var maskSt maskState
	var delimiterProbe sqldelimiter.Detector
	processed := int64(0)
	tables := make(map[tableIdentity]*Table)
	regionCount := 0
	regionBoundaries := regionBoundaryState{sourceSize: total}

	for processed < total {
		select {
		case <-ctx.Done():
			return Summary{}, ctx.Err()
		default:
		}

		want := opts.ChunkSize
		if remaining := total - processed; remaining < int64(want) {
			want = int(remaining)
		}
		carry := len(window)
		buf := window[carry : carry+want]
		n, err := r.ReadAt(buf, processed)
		if n < 0 || n > want {
			return Summary{}, fmt.Errorf("SQL analyzer source returned invalid byte count %d for a %d-byte read", n, want)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return Summary{}, err
		}
		if n == 0 {
			if processed < total {
				if errors.Is(err, io.EOF) {
					return Summary{}, io.ErrUnexpectedEOF
				}
				return Summary{}, io.ErrNoProgress
			}
			break
		}
		if index := bytes.IndexByte(buf[:n], 0); index >= 0 {
			return Summary{}, fmt.Errorf("%w at byte %d: SQL analysis requires UTF-8 text without NUL bytes", ErrUnsupportedLexicalConstruct, processed+int64(index))
		}
		if err := ctx.Err(); err != nil {
			return Summary{}, err
		}
		const probeBytes = 64 * 1024
		for i := 0; i < n; i += probeBytes {
			if err := ctx.Err(); err != nil {
				return Summary{}, err
			}
			if delimiterProbe.Scan(buf[i:min(i+probeBytes, n)]) {
				return Summary{}, fmt.Errorf("%w at byte %d", ErrUnsupportedDelimiter, delimiterProbe.Offset())
			}
		}

		window = window[:carry+n]
		windowStart := processed - int64(carry)
		processLimit := len(window) - analyzerCarrySize
		if errors.Is(err, io.EOF) {
			processLimit = len(window)
		}
		if processLimit < 0 {
			processLimit = 0
		}

		maskSt, scratch, err = processWindow(ctx, &summary, tables, &regionCount, &regionBoundaries, window, scratch, windowStart, processLimit, maskSt)
		if err != nil {
			return Summary{}, err
		}

		retained := copy(window, window[processLimit:])
		window = window[:retained]
		processed += int64(n)
		if opts.Progress != nil {
			opts.Progress(Progress{BytesProcessed: processed, BytesTotal: total})
		}
	}
	if delimiterProbe.Finish() {
		return Summary{}, fmt.Errorf("%w at byte %d", ErrUnsupportedDelimiter, delimiterProbe.Offset())
	}

	if len(window) > 0 {
		if err := ctx.Err(); err != nil {
			return Summary{}, err
		}
		maskSt, _, err = processWindow(ctx, &summary, tables, &regionCount, &regionBoundaries, window, scratch, total-int64(len(window)), len(window), maskSt)
		if err != nil {
			return Summary{}, err
		}
	}
	if maskSt.hasUnterminatedConstruct() {
		return Summary{}, fmt.Errorf("%w at byte %d: unterminated quoted literal, identifier, or block comment", ErrUnsupportedLexicalConstruct, maskSt.openingOffset)
	}
	if maskSt.restrictionKey != "" && !maskSt.restrictionClosed {
		return Summary{}, fmt.Errorf("%w at byte %d: missing pg_dump unrestrict command", ErrUnsupportedLexicalConstruct, maskSt.restrictionOffset)
	}
	if regionBoundaries.compound.Finish() {
		return Summary{}, ErrUnsupportedCompoundStatement
	}
	if err := clientHazardError(regionBoundaries.client.Finish(), total); err != nil {
		return Summary{}, err
	}
	if proof, ok := regionBoundaries.target.Finish(); ok {
		if err := verifyTargetPrefixOwnership(&regionBoundaries, proof); err != nil {
			return Summary{}, err
		}
	}
	if proof, ok := regionBoundaries.target.UnresolvedData(); ok {
		return Summary{}, unresolvedTargetPrefixError(proof)
	}
	if regionBoundaries.active {
		region := regionBoundaries.ref.table.Regions[regionBoundaries.ref.index]
		return Summary{}, fmt.Errorf("%w: %s statement at byte %d", ErrUnterminatedStatement, region.Kind, region.StartOffset)
	}

	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	if err := finalizeRegions(ctx, tables, regionCount, total); err != nil {
		return Summary{}, err
	}
	summary.ExternalDDL = regionBoundaries.externalDDL || regionBoundaries.compound.externalDDL
	summary.OtherDML = regionBoundaries.changes | regionBoundaries.compound.changes
	summary.Tables = make([]Table, 0, len(tables))
	for _, table := range tables {
		if len(summary.Tables)&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return Summary{}, err
			}
		}
		summary.Tables = append(summary.Tables, *table)
		if table.CreateOffset >= 0 {
			summary.CreateTables++
		}
		if table.InsertOffset >= 0 {
			summary.InsertTables++
		}
	}
	sort.Slice(summary.Tables, func(i, j int) bool {
		left := tablePrimaryOffset(summary.Tables[i])
		right := tablePrimaryOffset(summary.Tables[j])
		if left != right {
			return left < right
		}
		return summary.Tables[i].Name < summary.Tables[j].Name
	})
	if err := summary.checkIdentities(ctx); err != nil {
		return Summary{}, err
	}
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	return summary, nil
}

func normalizeOptions(opts Options) (Options, error) {
	switch {
	case opts.ChunkSize < 0:
		return Options{}, fmt.Errorf("%w: chunk size %d is negative", ErrInvalidOptions, opts.ChunkSize)
	case opts.ChunkSize == 0:
		opts.ChunkSize = DefaultChunkBytes
	case opts.ChunkSize > MaxChunkBytes:
		return Options{}, &LimitError{Kind: LimitChunkBytes, Limit: MaxChunkBytes, Observed: opts.ChunkSize}
	}
	return opts, nil
}
