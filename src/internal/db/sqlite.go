package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"novera/internal/bigfile/regularfile"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func validateSQLitePath(file string) error {
	if strings.TrimSpace(file) == "" {
		return errors.New("a SQLite file path is required")
	}
	if !filepath.IsAbs(file) {
		return errors.New("the SQLite file path must be absolute")
	}
	if filepath.Clean(file) != filepath.FromSlash(file) {
		return errors.New("choose a SQLite database without relative path segments")
	}
	return nil
}

func sqliteReadOnlyDSN(file string) (string, error) {
	if err := validateSQLitePath(file); err != nil {
		return "", err
	}
	info, err := os.Lstat(file)
	if err != nil {
		return "", fmt.Errorf("open SQLite database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("choose a regular SQLite database file")
	}
	// SQLite accepts a zero-byte file as an empty database, even in mode=ro.
	// A connection must target an existing database with a real header.
	if info.Size() < 100 {
		return "", errors.New("the file does not have a complete SQLite database header")
	}
	f, err := regularfile.OpenNoFollow(file)
	if err != nil {
		return "", err
	}
	var header [100]byte
	_, readErr := io.ReadFull(f, header[:])
	opened, statErr := f.Stat()
	_ = f.Close()
	if readErr != nil || statErr != nil || !os.SameFile(info, opened) || !bytes.Equal(header[:16], []byte("SQLite format 3\x00")) {
		return "", errors.New("the file does not have a valid SQLite database header")
	}
	if header[18] == 2 || header[19] == 2 {
		// mode=ro does not stop SQLite creating missing WAL/SHM sidecars. Do
		// not use immutable=1 for potentially live databases or delete files
		// that another process may own; refuse an incomplete WAL file set.
		for _, suffix := range []string{"-wal", "-shm"} {
			sidecar, err := os.Lstat(file + suffix)
			if err != nil || !sidecar.Mode().IsRegular() {
				return "", errors.New("this WAL-mode database requires its existing WAL and SHM sidecar files; open a copy saved without WAL mode or keep the complete database file set together")
			}
		}
	}

	// SQLite only applies mode=ro to file URIs. Encode the path separately
	// so a literal '?' or '%' in a filename cannot become a driver option.
	path := filepath.ToSlash(file)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // Windows drive letter
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_query_only=1&_busy_timeout=3000&_pragma=trusted_schema(OFF)"}
	return u.String(), nil
}

// Pin validation and the query to the same physical connection. Each operation
// uses a separate pool so that a user query's authorizer cannot leak to trusted
// metadata queries that need table-info pragmas.
func sqliteConnection(ctx context.Context, db *sql.DB, file string) (*sql.Conn, error) {
	expected, err := os.Lstat(file)
	if err != nil || !expected.Mode().IsRegular() {
		return nil, errors.New("the selected SQLite file is no longer available")
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, cleanDBErr(err)
	}
	if err := verifySQLiteConnection(ctx, conn, expected); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func verifySQLiteConnection(ctx context.Context, conn *sql.Conn, expected os.FileInfo) error {
	var mainFile string
	if err := conn.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&mainFile); err != nil {
		return fmt.Errorf("verify SQLite database: %w", err)
	}
	if actual, err := os.Stat(mainFile); err != nil || !os.SameFile(expected, actual) {
		return errors.New("SQLite opened a different file than the selected database")
	}
	if err := conn.Raw(func(driverConn any) error {
		check, ok := driverConn.(interface{ IsReadOnly(string) (bool, error) })
		if !ok {
			return errors.New("SQLite cannot verify database access mode")
		}
		if readOnly, err := check.IsReadOnly("main"); err != nil || !readOnly {
			return errors.New("SQLite did not open the database read-only")
		}
		return nil
	}); err != nil {
		return err
	}
	// A constant SELECT can succeed without touching the database header.
	// Verify the schema before trusting any result from the selected file.
	var schemaVersion int
	if err := conn.QueryRowContext(ctx, "PRAGMA main.schema_version").Scan(&schemaVersion); err != nil {
		return fmt.Errorf("verify SQLite schema: %w", err)
	}
	// Bound allocations inside SQLite before a cell reaches the Go scanner.
	// This limit also covers entire encoded records during sorts and joins.
	_, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_LENGTH, int(maxQueryResultBytes))
	return err
}

// Read-only file mode protects the main database. Limit compiled operations
// as well so user queries cannot change pragmas or attach other files.
func authorizeSQLiteRead(action sqlite.AuthorizerActionCode, object, name, _, _ string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthSelect, sqlite.AuthRead, sqlite.AuthRecursive:
		return sqlite.AuthorizerOK
	case sqlite.AuthFunction:
		if !strings.EqualFold(name, "load_extension") && !strings.EqualFold(name, rowFunction) {
			return sqlite.AuthorizerOK
		}
	case sqlite.AuthPragma:
		if strings.EqualFold(object, "data_version") && name == "" {
			return sqlite.AuthorizerOK
		}
	}
	return sqlite.AuthorizerDeny
}
