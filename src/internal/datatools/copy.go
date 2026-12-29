package datatools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"novera/internal/bigfile/plugins/csv"
)

// DumpTableToCSV extracts one table's data from a SQL dump into CSV, supporting
// both pg_dump COPY … FROM stdin blocks (tab-separated, pg escapes, \N) and
// mysqldump-style INSERT INTO … VALUES (…),(…) statements (SQL literals, NULL).
// The COPY/INSERT column list becomes the header (or col1..N if absent). found is
// false if neither form for the table is present. Streaming.
func DumpTableToCSV(r io.Reader, table string, w io.Writer) (rows int64, found bool, err error) {
	return DumpTableToCSVContext(context.Background(), r, table, w)
}

// DumpTableToCSVContext is the cancellable form of DumpTableToCSV.
func DumpTableToCSVContext(ctx context.Context, r io.Reader, table string, w io.Writer) (rows int64, found bool, err error) {
	d := newDumpScanner(ctx, r, false)
	cw := csv.NewRecordWriter(w, ',')
	match, err := matchDumpTable(table)
	if err != nil {
		return 0, false, err
	}
	var header []string
	var named bool
	write := func(names []string, fields []string) error {
		if header == nil {
			named = names != nil
			header = names
			if !named {
				header = make([]string, len(fields))
				for i := range header {
					header[i] = fmt.Sprintf("col%d", i+1)
				}
			}
			if _, err := namedCSVColumns(header); err != nil {
				return err
			}
			if err := cw.Write(header); err != nil {
				return err
			}
		}
		if named != (names != nil) || named && !slices.Equal(header, names) {
			return errors.New("column list or column order changed within the dump")
		}
		if fields == nil {
			return nil
		}
		if len(header) != len(fields) {
			return fmt.Errorf("row %d has %d values, expected %d", rows+1, len(fields), len(header))
		}
		if err := cw.Write(fields); err != nil {
			return err
		}
		rows++
		return nil
	}
	for {
		stmt, readErr := d.next()
		if readErr == io.EOF {
			break
		}
		selected, err := match(stmt.table)
		if err != nil {
			return rows, found, err
		}
		selected = selected && (stmt.kind == "copy" || stmt.kind == "insert")
		found = found || selected
		if readErr != nil {
			return rows, found, readErr
		}
		if !selected {
			if stmt.kind == "copy" {
				if err := d.copyRows(stmt.table, nil); err != nil {
					return rows, found, err
				}
			}
			continue
		}
		names, tail, err := stmt.columns()
		if err != nil {
			return rows, found, err
		}
		if stmt.kind == "insert" {
			// Backslashes in pg_dump --inserts and SQLite are literal by default.
			// Require MySQL-style quoted names before decoding their escapes.
			if strings.Contains(tail, "\\") && !strings.Contains(stmt.text[:len(stmt.text)-len(tail)], "`") {
				return rows, found, fmt.Errorf("at byte %d: ambiguous INSERT escapes; use a backtick-quoted MySQL dump or PostgreSQL text COPY", stmt.start)
			}
			err = parseSQLValues(tail, func(rec []string) error {
				if err := checkContext(ctx); err != nil {
					return err
				}
				return write(names, rec)
			})
		} else {
			if names != nil {
				if err := write(names, nil); err != nil {
					return rows, found, err
				}
			}
			err = d.copyRows(stmt.table, func(line []byte, end bool) error {
				if end {
					return nil
				}
				data := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
				if strings.Count(data, "\t") >= 1024 {
					return errors.New("COPY exceeds 1024 columns")
				}
				fields := strings.Split(data, "\t")
				for i, value := range fields {
					fields[i] = decodeCopyField(value)
					if !utf8.ValidString(fields[i]) {
						return fmt.Errorf("COPY column %d is not valid UTF-8", i+1)
					}
				}
				return write(names, fields)
			})
		}
		if err != nil {
			return rows, found, fmt.Errorf("at byte %d: %w", stmt.start, err)
		}
	}
	cw.Flush()
	return rows, found, cw.Error()
}

func decodeCopyField(raw string) string {
	if raw == "\\N" {
		return raw
	}
	return escapeNullMarker(pgUnescape(raw))
}

// pgUnescape decodes PostgreSQL COPY text-format backslash escapes.
func pgUnescape(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 't':
				b.WriteByte('\t')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'v':
				b.WriteByte('\v')
			case '\\':
				b.WriteByte('\\')
			default:
				if s[i] >= '0' && s[i] <= '7' {
					start := i
					for i+1 < len(s) && i-start < 2 && s[i+1] >= '0' && s[i+1] <= '7' {
						i++
					}
					value, _ := strconv.ParseUint(s[start:i+1], 8, 8)
					b.WriteByte(byte(value))
				} else if s[i] == 'x' && i+1 < len(s) && isHex(s[i+1]) {
					start := i + 1
					i++
					if i+1 < len(s) && isHex(s[i+1]) {
						i++
					}
					value, _ := strconv.ParseUint(s[start:i+1], 16, 8)
					b.WriteByte(byte(value))
				} else {
					// PostgreSQL documents only a finite escape set. Preserve an
					// unknown sequence byte-for-byte instead of silently deleting
					// the backslash and corrupting the value.
					b.WriteByte('\\')
					b.WriteByte(s[i])
				}
			}
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}
