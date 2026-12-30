package db

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"novera/internal/sqlguard"
)

// Keep network profiles available for explicit connection tests only. A
// read-only transaction is insufficient to constrain arbitrary SQL functions
// or bound every driver's allocations. Block discovery before reading secrets.
func (s *Service) queryProfile(id string) (Profile, error) {
	p, ok := s.profile(id)
	if !ok {
		return Profile{}, errors.New("connection not found")
	}
	if p.Kind != "sqlite" {
		return Profile{}, errors.New("only SQLite supports read-only queries and schema browsing; network profiles support connection tests only")
	}
	return p, nil
}

// ListTables returns base tables and views for the connection.
func (s *Service) ListTables(ctx context.Context, id string) ([]Table, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.queryProfile(id)
	if err != nil {
		return nil, err
	}
	return s.listTables(ctx, p)
}

func (s *Service) listTables(ctx context.Context, p Profile) ([]Table, error) {
	conn, err := s.open(p)
	if err != nil {
		return nil, cleanDBErr(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	pinned, err := sqliteConnection(ctx, conn, p.File)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	rows, err := pinned.QueryContext(ctx, `SELECT 'main', name, type FROM sqlite_master
		WHERE type IN ('table','view') AND name NOT GLOB 'sqlite_*' ORDER BY name`)
	if err != nil {
		return nil, cleanDBErr(err)
	}
	defer rows.Close()
	out := []Table{}
	var metadataBytes int64
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(out) >= maxMetadataObjects {
			return nil, fmt.Errorf("database metadata exceeds the %d-object limit", maxMetadataObjects)
		}
		schema := boundedTextScanner{limit: maxMetadataFieldBytes, label: "schema name"}
		name := boundedTextScanner{limit: maxMetadataFieldBytes, label: "table name"}
		typ := boundedTextScanner{limit: maxMetadataFieldBytes, label: "table type"}
		if err := rows.Scan(&schema, &name, &typ); err != nil {
			return nil, fmt.Errorf("scan database metadata: %w", err)
		}
		if err := validateTableIdentity(p.Kind, schema.value, name.value); err != nil {
			return nil, err
		}
		if err := consumeMetadataBudget(&metadataBytes, schema.value, name.value, typ.value); err != nil {
			return nil, err
		}
		out = append(out, Table{Schema: schema.value, Name: name.value, Type: normalizeTableType(typ.value)})
	}
	if err := rows.Err(); err != nil {
		return nil, cleanDBErr(err)
	}
	return out, nil
}

// ListColumns returns the columns of a table for the schema browser. The query
// is service-issued (not user SQL), and schema/table identity is always passed
// as bound data rather than interpolated into SQL.
func (s *Service) ListColumns(ctx context.Context, id, schema, table string) ([]Column, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.queryProfile(id)
	if err != nil {
		return nil, err
	}
	if err := validateTableIdentity(p.Kind, schema, table); err != nil {
		return nil, err
	}
	conn, err := s.open(p)
	if err != nil {
		return nil, cleanDBErr(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	out := []Column{}
	var metadataBytes int64
	pinned, err := sqliteConnection(ctx, conn, p.File)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()

	// The table-valued PRAGMA accepts literal identifiers as bound values.
	// Include generated columns and omit hidden virtual-table controls.
	rows, err := pinned.QueryContext(ctx,
		`SELECT name, type, "notnull" FROM pragma_table_xinfo(?, ?) WHERE hidden <> 1 ORDER BY cid`,
		table, schema,
	)
	if err != nil {
		return nil, cleanDBErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(out) >= maxMetadataColumns {
			return nil, fmt.Errorf("table metadata exceeds the %d-column limit", maxMetadataColumns)
		}
		name := boundedTextScanner{limit: maxMetadataFieldBytes, label: "column name"}
		ctype := boundedTextScanner{limit: maxMetadataFieldBytes, label: "column type"}
		var notnull int
		if err := rows.Scan(&name, &ctype, &notnull); err != nil {
			return nil, fmt.Errorf("scan column metadata: %w", err)
		}
		if name.null || name.value == "" {
			return nil, errors.New("database returned an empty column name")
		}
		if err := consumeMetadataBudget(&metadataBytes, name.value, ctype.value); err != nil {
			return nil, err
		}
		out = append(out, Column{Name: name.value, Type: ctype.value, Nullable: notnull == 0})
	}
	if err := rows.Err(); err != nil {
		return nil, cleanDBErr(err)
	}
	return out, nil
}

// BuildTableQuery constructs the schema-browser preview query inside the
// backend, where the connection dialect is known. The renderer supplies
// identity as structured data and never interpolates identifiers into SQL.
func (s *Service) BuildTableQuery(id, schema, table string, limit int) (string, error) {
	p, ok := s.profile(id)
	if !ok {
		return "", errors.New("connection not found")
	}
	if err := validateTableIdentity(p.Kind, schema, table); err != nil {
		return "", err
	}
	if limit <= 0 {
		limit = defaultTablePreviewLimit
	}
	if limit > maxRowLimit {
		limit = maxRowLimit
	}
	quotedSchema, err := quoteDBIdentifier(p.Kind, schema)
	if err != nil {
		return "", err
	}
	quotedTable, err := quoteDBIdentifier(p.Kind, table)
	if err != nil {
		return "", err
	}
	return "SELECT * FROM " + quotedSchema + "." + quotedTable + " LIMIT " + strconv.Itoa(limit), nil
}

// Query runs a guarded, read-only SELECT and returns columns + rows.
func (s *Service) Query(ctx context.Context, id, query string, limit int) (QueryResult, error) {
	if err := ctx.Err(); err != nil {
		return QueryResult{}, err
	}
	p, err := s.queryProfile(id)
	if err != nil {
		return QueryResult{}, err
	}
	return s.query(ctx, p, query, limit)
}

func (s *Service) query(ctx context.Context, p Profile, query string, limit int) (QueryResult, error) {
	parent := ctx
	safe, err := sqlguard.NormalizeReadOnly(query, sqlguard.Options{Kind: p.Kind, AllowWith: true})
	if err != nil {
		return QueryResult{}, err
	}
	if limit <= 0 {
		limit = defaultRowLimit
	}
	if limit > maxRowLimit {
		limit = maxRowLimit
	}

	conn, err := s.open(p)
	if err != nil {
		return QueryResult{}, cleanDBErr(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	start := time.Now()
	result, err := querySQLiteReadOnly(ctx, conn, p.File, safe, limit)
	if err != nil {
		if ctx.Err() != nil {
			return QueryResult{}, databaseOperationTimeout(parent, ctx, "Query", queryTimeout)
		}
		return QueryResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return QueryResult{}, databaseOperationTimeout(parent, ctx, "Query", queryTimeout)
	}
	result.RowCount = len(result.Rows)
	result.ElapsedMs = time.Since(start).Milliseconds()
	return result, nil
}

func validateMetadataIdentifier(label, value string) error {
	if value == "" {
		return fmt.Errorf("%s is empty", label)
	}
	if len(value) > maxMetadataFieldBytes {
		return fmt.Errorf("%s exceeds the %d-byte limit", label, maxMetadataFieldBytes)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s is not valid UTF-8", label)
	}
	if strings.IndexByte(value, 0) >= 0 {
		return fmt.Errorf("%s contains a NUL byte", label)
	}
	return nil
}

func validateTableIdentity(kind, schema, table string) error {
	if !validKind(kind) {
		return fmt.Errorf("unsupported kind %q", kind)
	}
	if err := validateMetadataIdentifier("schema name", schema); err != nil {
		return err
	}
	if err := validateMetadataIdentifier("table name", table); err != nil {
		return err
	}
	if kind == "sqlite" && schema != "main" {
		return errors.New("SQLite schema must be main")
	}
	return nil
}

func quoteDBIdentifier(kind, identifier string) (string, error) {
	switch kind {
	case "sqlite", "postgres":
		return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`, nil
	case "mysql":
		return "`" + strings.ReplaceAll(identifier, "`", "``") + "`", nil
	default:
		return "", fmt.Errorf("unsupported kind %q", kind)
	}
}

func normalizeTableType(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if strings.Contains(t, "view") {
		return "view"
	}
	return "table"
}
