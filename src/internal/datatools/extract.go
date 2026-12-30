package datatools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ExtractSQLTable writes every ordered statement/data span owned by table. It
// does not assume the table's DDL and data are adjacent, so all-DDL-then-all-data
// dumps and repeated INSERT/COPY blocks remain complete.
func ExtractSQLTable(r io.Reader, table string, w io.Writer) (bytes int64, found bool, err error) {
	return ExtractSQLTableContext(context.Background(), r, table, w)
}

func ExtractSQLTableContext(ctx context.Context, r io.Reader, table string, w io.Writer) (bytes int64, found bool, err error) {
	d := newDumpScanner(ctx, r, false)
	cw := &countWriter{w: w}
	match, err := matchDumpTable(table)
	if err != nil {
		return 0, false, err
	}
	for {
		stmt, err := d.next()
		if err == io.EOF {
			if found {
				err := writeRestriction(cw, "unrestrict", d.restriction)
				return cw.n, found, err
			}
			return cw.n, found, nil
		}
		if err != nil {
			return cw.n, found, err
		}
		selected, err := match(stmt.table)
		if err != nil {
			return cw.n, found, err
		}
		if selected {
			if !found {
				if err := writeRestriction(cw, "restrict", d.restriction); err != nil {
					return cw.n, false, err
				}
			}
			found = true
			if _, err := io.WriteString(cw, stmt.text+"\n"); err != nil {
				return cw.n, found, err
			}
		}
		if stmt.kind == "copy" {
			err = d.copyRows(stmt.table, func(line []byte, _ bool) error {
				if selected {
					return writeAll(cw, line)
				}
				return nil
			})
			if err != nil {
				return cw.n, found, err
			}
		}
	}
}

// A bare request can resolve to one qualified name, never two. Match the
// parsed final segment rather than dots inside a quoted table identifier.
func matchDumpTable(table string) (func(string) (bool, error), error) {
	if strings.TrimSpace(table) == "" {
		return nil, errors.New("table name is required")
	}
	want, tail, err := tableIdentifier(strings.TrimSpace(table))
	if err != nil || tail != "" {
		return nil, errors.New("invalid table name")
	}
	matched := ""
	return func(candidate string) (bool, error) {
		if candidate == "" {
			return false, nil
		}
		if candidate != want {
			_, rest, err := readIdentifier(candidate)
			if err != nil || rest != "."+want {
				return false, nil
			}
		}
		if matched != "" && matched != candidate {
			return false, fmt.Errorf("ambiguous table %q; specify the schema", table)
		}
		matched = candidate
		return true, nil
	}, nil
}
