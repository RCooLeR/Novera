package workspace

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"novera/internal/bigfile/plugins/csv"
)

func TestCSVTableBoundsUnclosedRecordsBeforeBuildingCell(t *testing.T) {
	root := t.TempDir()
	s := New()
	if _, err := s.Open(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	path := filepath.Join(root, "broken.csv")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("id,note\n1,\"never closed\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(csv.MaxLogicalRecordBytes + 256); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TableInfo(t.Context(), "broken.csv", ""); !errors.Is(err, csv.ErrCSVRecordTooLarge) {
		t.Fatalf("background index error = %v", err)
	}
	for _, col := range []int{-1, 0} {
		if _, err := s.QueryTable(t.Context(), "broken.csv", TableQuery{Limit: 10, SortCol: col, SortDir: 1}); !errors.Is(err, csv.ErrCSVRecordTooLarge) {
			t.Fatalf("query sort column %d error = %v", col, err)
		}
	}
}

func TestCSVGridOffsetsKeepOnlyInitialBOMOutOfCells(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.csv")
	const header = "\ufeff\"id\",name\r\n"
	if err := os.WriteFile(path, []byte(header+"\ufeff1,one\n2,two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cols, table, err := openTableIter(path, "data.csv", "")
	if err != nil {
		t.Fatal(err)
	}
	table.close()
	if len(cols) != 2 || cols[0] != "id" {
		t.Fatalf("header = %q", cols)
	}
	n, offsets, err := scanCSVRows(t.Context(), path, ',')
	if err != nil || n != 2 || len(offsets) != 1 || offsets[0] != int64(len(header)) {
		t.Fatalf("rows = %d offsets = %v error = %v", n, offsets, err)
	}
	it, err := openCSVIterAt(path, ',', offsets[0])
	if err != nil {
		t.Fatal(err)
	}
	defer it.close()
	row, ok, err := it.next()
	if err != nil || !ok || row[0] != "\ufeff1" {
		t.Fatalf("indexed row = %q error = %v", row, err)
	}
}

func TestCSVGridRejectsInvalidInput(t *testing.T) {
	for _, data := range []string{"id,note\n1,\"unclosed\n2,x\n", "id,note\n1,\xff\n", "\xff\xfei\x00d\x00", "id\x00,name\n1,test\n"} {
		r, err := csv.NewGridReader(strings.NewReader(data), ',', 0)
		if err == nil {
			_, err = r.Read()
			if err == nil {
				_, err = r.Read()
			}
		}
		if err == nil || err == io.EOF {
			t.Fatalf("accepted malformed input %q", data)
		}
	}
}
