package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// The driver watches cancellation throughout ExecContext, but QueryContext
// interrupts CPU work only until the first row. Run the SELECT under
// ExecContext and collect each row through a private SQLite scalar function.
// This streams results without materializing the full query in a temp table.
const rowFunction = "novera_result_row"

type rowCallback func([]driver.Value) error

// Driver registrations live for the process lifetime. Register once, keep the
// driver private and retire each random request key when its statement ends.
var rowCallbacks sync.Map
var queryDriver = sync.OnceValues(func() (*sqlite.Driver, error) {
	d := &sqlite.Driver{}
	err := d.RegisterFunction(rowFunction, &sqlite.FunctionImpl{
		NArgs:        -1,
		VolatileArgs: true, // the scanner copies retained strings and encodes blobs
		Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if len(args) >= 2 {
				key, _ := args[0].(string)
				if callback, ok := rowCallbacks.Load(key); ok {
					return nil, callback.(rowCallback)(args[1:])
				}
			}
			return nil, errors.New("unrecognized SQLite result request")
		},
	})
	return d, err
})

type sqliteConnector struct {
	driver *sqlite.Driver
	dsn    string
}

func (c sqliteConnector) Driver() driver.Driver { return c.driver }
func (c sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}

func openSQLite(dsn string) (*sql.DB, error) {
	d, err := queryDriver()
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(sqliteConnector{d, dsn}), nil
}

func querySQLiteReadOnly(ctx context.Context, db *sql.DB, file, query string, limit int) (QueryResult, error) {
	conn, err := sqliteConnection(ctx, db, file)
	if err != nil {
		return QueryResult{}, err
	}
	defer conn.Close()
	if err := prepareSQLiteVirtualTables(ctx, conn); err != nil {
		return QueryResult{}, err
	}
	cols, err := sqliteQueryColumns(conn, query)
	if err != nil {
		return QueryResult{}, err
	}
	used, err := queryHeaderBudget(cols)
	if err != nil {
		return QueryResult{}, err
	}

	result := QueryResult{Columns: cols, Rows: [][]string{}, Nulls: [][]bool{}}
	err = streamSQLiteRows(ctx, conn, query, len(cols), limit, func(values []driver.Value) error {
		if len(result.Rows) >= limit {
			result.Truncated = true
			result.TruncationReason = queryTruncatedRows
			return nil
		}
		used += int64(32 + len(cols)*18) // punctuation and three boolean masks
		row := make([]string, len(cols))
		nulls := make([]bool, len(cols))
		binary := make([]bool, len(cols))
		clipped := make([]bool, len(cols))
		rowClipped := false
		for i, value := range values {
			cell := boundedTextScanner{
				limit: maxQueryCellBytes, label: fmt.Sprintf("query cell in column %q", cols[i]),
				nullText: "NULL", queryValue: true, budgetUsed: &used, budgetLimit: maxQueryResultBytes,
			}
			if err := cell.Scan(value); err != nil {
				return fmt.Errorf("scan query row %d: %w", len(result.Rows)+1, err)
			}
			row[i], nulls[i], binary[i], clipped[i] = cell.value, cell.null, cell.binary, cell.clipped
			rowClipped = rowClipped || cell.clipped
		}
		result.Rows = append(result.Rows, row)
		result.Nulls = append(result.Nulls, nulls)
		result.Binary = append(result.Binary, binary)
		result.Clipped = append(result.Clipped, clipped)
		if rowClipped {
			result.Truncated = true
			result.TruncationReason = queryTruncatedValue
		}
		return nil
	})
	if errors.Is(err, errQueryResultByteLimit) {
		result.Truncated = true
		result.TruncationReason = queryTruncatedBytes
	} else if len(result.Rows) > 0 && isSQLiteValueLimit(err) {
		result.Truncated = true
		result.TruncationReason = queryTruncatedValue
	} else if err != nil {
		return QueryResult{}, err
	}
	return result, nil
}

// R*Tree prepares its shadow-table mutation statements while connecting, even
// for a read-only SELECT. Initialize virtual tables through trusted metadata on
// this read-only/query-only connection before denying mutation preparation for
// user SQL. No write authorizer exception is granted to the user statement.
func prepareSQLiteVirtualTables(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table' AND sql LIKE 'CREATE VIRTUAL TABLE%'`)
	if err != nil {
		return err
	}
	var names []string
	var used int64
	for rows.Next() {
		if len(names) >= maxMetadataObjects {
			_ = rows.Close()
			return errors.New("too many virtual tables to initialize safely")
		}
		name := boundedTextScanner{limit: maxMetadataFieldBytes, label: "virtual table name"}
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		if err := consumeMetadataBudget(&used, name.value); err != nil {
			_ = rows.Close()
			return err
		}
		names = append(names, name.value)
	}
	rowErr := rows.Err()
	closeErr := rows.Close()
	if rowErr != nil {
		return rowErr
	}
	if closeErr != nil {
		return closeErr
	}
	for _, name := range names {
		var columns int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_xinfo(?, 'main')`, name).Scan(&columns); err != nil {
			return fmt.Errorf("initialize virtual table metadata: %w", err)
		}
	}
	return nil
}

func isSQLiteValueLimit(err error) bool {
	driverError, ok := errors.AsType[*sqlite.Error](err)
	return ok && driverError.Code()&0xff == sqlite3.SQLITE_TOOBIG
}

// Prepare the original query under the authorizer first. This preserves exact
// names (including duplicates) and keeps the collecting function off limits to
// user expressions. The generated outer SELECT is its only permitted caller.
func sqliteQueryColumns(conn *sql.Conn, query string) ([]string, error) {
	var columns []string
	err := conn.Raw(func(raw any) error {
		c, ok := raw.(interface {
			sqlite.AuthorizerRegisterer
			ColumnInfo(string) ([]sqlite.ColumnInfo, error)
		})
		if !ok {
			return errors.New("SQLite cannot enforce read-only queries")
		}
		if err := c.RegisterAuthorizer(authorizeSQLiteRead); err != nil {
			return err
		}
		info, err := c.ColumnInfo(query)
		if err != nil {
			return err
		}
		if len(info) == 0 {
			return errors.New("expected a query returning columns")
		}
		for _, col := range info {
			columns = append(columns, col.Name)
		}
		return nil
	})
	return columns, err
}

func streamSQLiteRows(ctx context.Context, conn *sql.Conn, query string, count, limit int, visit rowCallback) error {
	key, err := newID()
	if err != nil {
		return err
	}
	err = conn.Raw(func(raw any) error {
		reg, ok := raw.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("SQLite cannot enforce read-only queries")
		}
		allowed := true
		return reg.RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, name, arg, schema, source string) sqlite.AuthorizerReturnCode {
			if allowed && action == sqlite.AuthFunction && arg == rowFunction && source == "" {
				allowed = false
				return sqlite.AuthorizerOK
			}
			return authorizeSQLiteRead(action, name, arg, schema, source)
		})
	})
	if err != nil {
		return err
	}
	// CTE names and aliases are generated here. Never interpolate a column
	// label from the database. The input is the guarded, precompiled SELECT.
	names := make([]string, count)
	for i := range names {
		names[i] = "c" + strconv.Itoa(i)
	}
	aliases := strings.Join(names, ",")
	stmt := fmt.Sprintf("WITH q%s(%s) AS (\n%s\n) SELECT %s('%s',%s) FROM q%s LIMIT %d", key, aliases, query, rowFunction, key, aliases, key, limit+1)
	var scanErr error
	rowCallbacks.Store(key, rowCallback(func(values []driver.Value) error {
		if len(values) != count {
			return errors.New("unexpected SQLite result width")
		}
		scanErr = visit(values)
		return scanErr
	}))
	defer rowCallbacks.Delete(key)
	_, err = conn.ExecContext(ctx, stmt)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanErr != nil {
		return scanErr
	}
	return err
}
