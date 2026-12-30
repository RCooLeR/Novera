package db

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLiteProfileRequiresExistingDatabase(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing.sqlite")
	text := filepath.Join(root, "notes.txt")
	empty := filepath.Join(root, "empty.sqlite")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(text, []byte(strings.Repeat("This is a text document, not a SQLite database. ", 4)), 0o600); err != nil {
		t.Fatal(err)
	}
	plain := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: text}}}
	if _, err := plain.Query(t.Context(), "local", "SELECT 1", 1); err == nil {
		t.Fatal("a constant query accepted a non-database file")
	}
	for _, path := range []string{missing, root, text, empty} {
		s := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: path}}}
		if result, err := s.TestProfile(t.Context(), "local"); err != nil || result.OK || result.Message == "" {
			t.Errorf("test profile %q = %+v, %v, want a connection failure", path, result, err)
		}
	}
	s := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: missing}}}
	if _, err := s.Query(t.Context(), "local", "SELECT 1", 1); err == nil {
		t.Fatal("opened missing database")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing database was created or inaccessible: %v", err)
	}
}

func TestSQLiteRejectsRelativeProfilePathBeforeSaving(t *testing.T) {
	svc := &Service{path: filepath.Join(t.TempDir(), "profiles.json")}
	if _, err := svc.SaveProfile(Profile{Name: "Local", Kind: "sqlite", File: "relative.db"}); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("save accepted a relative SQLite path: %v", err)
	}
	if _, err := os.Stat(svc.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejecting a relative path changed the saved profiles: %v", err)
	}
}

func TestSQLiteVirtualTablesRemainQueryableAndReadOnly(t *testing.T) {
	path := seedSQLite(t)
	seed, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Exec(`CREATE VIRTUAL TABLE search USING fts5(body); INSERT INTO search VALUES ('synthetic text'); CREATE VIRTUAL TABLE bounds USING rtree(id, lo, hi); INSERT INTO bounds VALUES (7, 1, 9);`); err != nil {
		_ = seed.Close()
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: path}}}
	for _, tc := range []struct{ query, want string }{
		{`SELECT body FROM search`, "synthetic text"},
		{`SELECT body FROM search WHERE search MATCH 'synthetic'`, "synthetic text"},
		{`SELECT id FROM bounds WHERE lo <= 2 AND hi >= 2`, "7"},
	} {
		result, err := svc.Query(t.Context(), "local", tc.query, 10)
		if err != nil || len(result.Rows) != 1 || result.Rows[0][0] != tc.want {
			t.Fatalf("virtual query %q = %+v, %v", tc.query, result, err)
		}
	}
	for _, query := range []string{`INSERT INTO bounds VALUES (8, 1, 2)`, `DELETE FROM search`, `PRAGMA data_version=1`, `ATTACH ':memory:' AS other`} {
		if _, err := svc.Query(t.Context(), "local", query, 10); err == nil {
			t.Fatalf("mutation was accepted: %s", query)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("virtual table browsing changed database bytes")
	}
}

func TestSQLiteIncompleteWALSetIsRefusedWithoutCreatingSidecars(t *testing.T) {
	path := seedSQLite(t)
	seed, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Exec(`PRAGMA journal_mode=WAL; INSERT INTO users VALUES (3, 'Synthetic');`); err != nil {
		_ = seed.Close()
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("seed retained sidecar %s: %v", suffix, err)
		}
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: path}}}
	result, err := svc.TestProfile(t.Context(), "local")
	if err != nil || result.OK || !strings.Contains(result.Message, "sidecar") {
		t.Fatalf("WAL test result = %+v, %v", result, err)
	}
	if _, err := svc.Query(t.Context(), "local", "SELECT * FROM users", 10); err == nil || !strings.Contains(err.Error(), "sidecar") {
		t.Fatalf("incomplete WAL query = %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("browsing created sidecar %s: %v", suffix, err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("refused WAL inspection changed database bytes")
	}
}

func TestSQLiteCompleteLiveWALSetRemainsReadable(t *testing.T) {
	path := seedSQLite(t)
	seed, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	if _, err := seed.Exec(`PRAGMA journal_mode=WAL; INSERT INTO users VALUES (3, 'Synthetic');`); err != nil {
		t.Fatal(err)
	}
	svc := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: path}}}
	result, err := svc.Query(t.Context(), "local", "SELECT name FROM users WHERE id=3", 10)
	if err != nil || len(result.Rows) != 1 || result.Rows[0][0] != "Synthetic" {
		t.Fatalf("live WAL query = %+v, %v", result, err)
	}
}

func TestSQLitePreservesCompletedRowsBeforeAnOversizedValue(t *testing.T) {
	svc := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: seedSQLite(t)}}}
	for _, query := range []string{
		"SELECT 1 AS value UNION ALL SELECT zeroblob(8388609) UNION ALL SELECT 3",
	} {
		got, err := svc.Query(t.Context(), "local", query, 10)
		if err != nil || got.RowCount != 1 || !got.Truncated || got.TruncationReason != queryTruncatedValue || got.Rows[0][0] != "1" {
			t.Fatalf("partial result = %+v, %v", got, err)
		}
	}
}

func TestSQLiteColumnListIncludesGeneratedColumns(t *testing.T) {
	file := seedSQLite(t)
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE computed(a INTEGER, b INTEGER GENERATED ALWAYS AS (a * 2) VIRTUAL, c INTEGER GENERATED ALWAYS AS (a * 3) STORED)`); err != nil {
		t.Fatal(err)
	}
	svc := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: file}}}
	columns, err := svc.ListColumns(t.Context(), "local", "main", "computed")
	if err != nil || len(columns) != 3 || columns[0].Name != "a" || columns[1].Name != "b" || columns[2].Name != "c" {
		t.Fatalf("generated columns = %+v, %v", columns, err)
	}
}

func TestSQLiteReadOnlyIdentityAndCancellation(t *testing.T) {
	p := Profile{ID: "local", Kind: "sqlite", File: seedSQLite(t)}
	s := &Service{profiles: []Profile{p}}
	db, err := s.open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var timeout int
	if err := db.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 3000 {
		t.Fatalf("busy_timeout = %d, %v", timeout, err)
	}
	if conn, err := sqliteConnection(t.Context(), db, seedSQLite(t)); err == nil {
		conn.Close()
		t.Fatal("accepted a different database file")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.TestProfile(ctx, p.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled TestProfile error = %v", err)
	}
	if _, err := s.ListTables(ctx, p.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ListTables error = %v", err)
	}
	if _, err := s.ListColumns(ctx, p.ID, "", "users"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ListColumns error = %v", err)
	}
	if _, err := s.Query(ctx, p.ID, "SELECT id FROM users", 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Query error = %v", err)
	}
	if result, err := s.Query(t.Context(), p.ID, "SELECT id FROM users", 1); err != nil || result.RowCount != 1 {
		t.Fatalf("query after cancellation = %+v, %v", result, err)
	}
}

func TestSQLiteCancelAfterFirstRowReleasesReader(t *testing.T) {
	p := Profile{ID: "local", Kind: "sqlite", File: seedSQLite(t)}
	s := &Service{profiles: []Profile{p}}
	db, err := s.open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := sqliteConnection(t.Context(), db, p.File)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The expensive part starts after the first record. Keep it finite so a
	// regression cannot strand an unbounded recursive query in the test suite.
	const query = "WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<500000) SELECT x FROM n WHERE x IN (1,500000)"
	columns, err := sqliteQueryColumns(conn, query)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := make(chan struct{})
	go func() {
		select {
		case <-first:
			cancel()
		case <-ctx.Done():
		}
	}()
	count := 0
	err = streamSQLiteRows(ctx, conn, query, len(columns), 10, func(_ []driver.Value) error {
		count++
		if count == 1 {
			close(first)
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || count != 1 {
		t.Fatalf("after cancel: %d rows, %v", count, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if db.Stats().InUse != 0 {
		t.Fatal("canceled query retained the connection")
	}
	if result, err := s.Query(t.Context(), p.ID, "SELECT id FROM users", 1); err != nil || result.RowCount != 1 {
		t.Fatalf("follow-up: %+v, %v", result, err)
	}
}

func TestSQLitePreservesDeclaredDatesDuplicateNamesAndOrder(t *testing.T) {
	file := seedSQLite(t)
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE sqlite1data(d DATE, t DATETIME); INSERT INTO sqlite1data VALUES('2026-01-02', '2026-01-02 10:00:00.123456789')"); err != nil {
		t.Fatal(err)
	}
	s := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: file}}}
	tables, err := s.ListTables(t.Context(), "local")
	if err != nil || len(tables) != 2 {
		t.Fatalf("metadata: %+v, %v", tables, err)
	}
	got, err := s.Query(t.Context(), "local", "SELECT d AS x, t AS x, 1234567.0 AS x FROM sqlite1data", 2)
	if err != nil || got.RowCount != 1 || strings.Join(got.Columns, "/") != "x/x/x" || strings.Join(got.Rows[0], "/") != "2026-01-02/2026-01-02 10:00:00.123456789/1234567" {
		t.Fatalf("typed query: %+v, %v", got, err)
	}
	got, err = s.Query(t.Context(), "local", "SELECT name FROM users ORDER BY name DESC LIMIT 1", 2)
	if err != nil || got.RowCount != 1 || got.Rows[0][0] == "Ada" || got.Truncated {
		t.Fatalf("ordered query: %+v, %v", got, err)
	}
	got, err = s.Query(t.Context(), "local", "SELECT name FROM users WHERE 0", 1)
	if err != nil || len(got.Columns) != 1 || len(got.Rows) != 0 {
		t.Fatalf("empty query: %+v, %v", got, err)
	}
}

func TestSQLiteQueryPreservesBinaryNullAndText(t *testing.T) {
	s := &Service{profiles: []Profile{{ID: "local", Kind: "sqlite", File: seedSQLite(t)}}}
	got, err := s.Query(t.Context(), "local", "SELECT x'00ffff', '0x00ffff', NULL, 'NULL', 9007199254740993, x'', CAST(x'ff' AS TEXT)", 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.RowCount != 1 || strings.Join(got.Rows[0], "/") != "0x00ffff/0x00ffff/NULL/NULL/9007199254740993/0x/0xff" {
		t.Fatalf("wrong display values: %+v", got)
	}
	for i := range got.Rows[0] {
		if got.Binary[0][i] != (i == 0 || i == 5 || i == 6) || got.Nulls[0][i] != (i == 2) {
			t.Fatalf("wrong masks for column %d: %+v", i, got)
		}
	}
}

func TestSQLiteProfileOpensExactPathReadOnly(t *testing.T) {
	path := seedSQLite(t)
	file := filepath.Join(filepath.Dir(path), "orders #1 + %25 Ω.sqlite")
	if err := os.Rename(path, file); err != nil {
		t.Fatal(err)
	}
	p := Profile{ID: "local", Kind: "sqlite", File: file}
	s := &Service{profiles: []Profile{p}}
	if result, err := s.TestProfile(t.Context(), "local"); err != nil || !result.OK {
		t.Fatalf("connection failed: %+v, %v", result, err)
	}
	conn, err := s.open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c, err := conn.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Exercise the file open mode independently of the query guard and pragma.
	if _, err := c.ExecContext(t.Context(), "PRAGMA query_only = OFF"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExecContext(t.Context(), "UPDATE users SET name = 'changed' WHERE id = 1"); err == nil {
		t.Fatal("the driver opened a writable database")
	}
	got, err := s.Query(t.Context(), "local", "WITH names AS (SELECT name FROM users) SELECT upper(name) FROM names ORDER BY name", 5)
	if err != nil || len(got.Rows) != 2 || got.Rows[0][0] != "ADA" {
		t.Fatalf("read after refused write = %+v, %v", got, err)
	}
}

func TestSQLiteAuthorizerRejectsConnectionChanges(t *testing.T) {
	p := Profile{Kind: "sqlite", File: seedSQLite(t)}
	db, err := (&Service{}).open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, query := range []string{"PRAGMA query_only = OFF", "ATTACH ':memory:' AS scratch", "CREATE TEMP TABLE scratch(id)", "SELECT novera_result_row('x',1)"} {
		_, err := querySQLiteReadOnly(t.Context(), db, p.File, query, 1)
		if err == nil {
			t.Errorf("SQLite authorizer accepted %q", query)
		}
	}
}
