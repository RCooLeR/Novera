package workspace

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// GHSA-jw42-f3rr-4cc3: Columns reads ahead into the next row, so validating
// only Rows.Next leaves a huge row number able to produce endless blank rows.
// Bound the test's own iteration so the vulnerable dependency fails promptly.
func TestXLSXRowNumbersAreBounded(t *testing.T) {
	for _, tc := range []struct {
		name       string
		invalidRow int
		rowNumber  int64
		spilled    bool
	}{
		{name: "first_row", invalidRow: 1, rowNumber: excelize.TotalRows + 1},
		{name: "header_read_ahead", invalidRow: 2, rowNumber: excelize.TotalRows + 1},
		{name: "data_read_ahead", invalidRow: 3, rowNumber: 1 << 60},
		{name: "first_row_spilled", invalidRow: 1, rowNumber: excelize.TotalRows + 1, spilled: true},
		{name: "header_read_ahead_spilled", invalidRow: 2, rowNumber: excelize.TotalRows + 1, spilled: true},
		{name: "data_read_ahead_spilled", invalidRow: 3, rowNumber: 1 << 60, spilled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := t.TempDir()
			t.Setenv("TMPDIR", tempDir)
			t.Setenv("TMP", tempDir)
			t.Setenv("TEMP", tempDir)
			var sheet strings.Builder
			sheet.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
			for row := 1; row <= tc.invalidRow; row++ {
				r := int64(row)
				if row == tc.invalidRow {
					r = tc.rowNumber
				}
				fmt.Fprintf(&sheet, `<row r="%d"><c t="inlineStr"><is><t>value</t></is></c></row>`, r)
			}
			sheet.WriteString(`</sheetData></worksheet>`)
			if tc.spilled {
				sheet.WriteString(strings.Repeat(" ", maxXlsxXMLMemoryBytes))
			}
			path := workbookWithWorksheetXML(t, sheet.String())
			_, iter, err := openTableIter(path, filepath.Base(path), "")
			if iter != nil {
				t.Cleanup(iter.close)
				for step := 0; step < tc.invalidRow && err == nil; step++ {
					_, _, err = iter.next()
				}
				iter.close()
			}
			if !errors.Is(err, excelize.ErrMaxRows) {
				t.Fatalf("row number %d: got %v, want ErrMaxRows within %d reads", tc.rowNumber, err, tc.invalidRow)
			}
			entries, readErr := os.ReadDir(tempDir)
			if readErr != nil || len(entries) != 0 {
				t.Fatalf("workbook temporary files leaked: entries=%v err=%v", entries, readErr)
			}
		})
	}
}

func workbookWithWorksheetXML(t *testing.T, sheet string) string {
	t.Helper()
	book := excelize.NewFile()
	defer book.Close()
	source, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(source.Bytes()), int64(source.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	patched := false
	for _, file := range zr.File {
		if file.Name != "xl/worksheets/sheet1.xml" {
			if err := zw.Copy(file); err != nil {
				t.Fatal(err)
			}
			continue
		}
		patched = true
		w, err := zw.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, sheet); err != nil {
			t.Fatal(err)
		}
	}
	if !patched {
		t.Fatal("fixture does not contain sheet1.xml")
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "row-numbers.xlsx")
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Exercise both shared-string storage paths through the application's iterator.
// The security-patched dependency treats invalid indices as empty cells in both
// paths; neither may panic, expose another string, or leak temporary files.
func TestXLSXSharedStringIndicesAreValidated(t *testing.T) {
	for _, tc := range []struct {
		name    string
		row     int
		index   int
		spilled bool
	}{
		{name: "valid", row: 2, index: 1},
		{name: "negative_header", row: 1, index: -1},
		{name: "negative_data", row: 2, index: -1},
		{name: "past_end_header", row: 1, index: 2},
		{name: "past_end_data", row: 2, index: 2},
		{name: "valid_spilled", row: 2, index: 1, spilled: true},
		{name: "negative_header_spilled", row: 1, index: -1, spilled: true},
		{name: "negative_data_spilled", row: 2, index: -1, spilled: true},
		{name: "past_end_header_spilled", row: 1, index: 2, spilled: true},
		{name: "past_end_data_spilled", row: 2, index: 2, spilled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Route Excelize's spill files into a dedicated directory and prove
			// that both successful and failed iterators remove them when closed.
			tempDir := t.TempDir()
			t.Setenv("TMPDIR", tempDir)
			t.Setenv("TMP", tempDir)
			t.Setenv("TEMP", tempDir)
			path := workbookWithSharedStringIndex(t, tc.row, tc.index, tc.spilled)
			header, iter, err := openTableIter(path, filepath.Base(path), "")
			if iter != nil {
				t.Cleanup(iter.close)
			}
			var row []string
			var ok bool
			if err == nil {
				row, ok, err = iter.next()
			}
			if iter != nil {
				iter.close()
			}
			entries, readErr := os.ReadDir(tempDir)
			if readErr != nil || len(entries) != 0 {
				t.Fatalf("workbook temporary files leaked: entries=%v err=%v", entries, readErr)
			}
			if tc.index < 0 || tc.index >= 2 {
				// The dependency treats invalid indices as empty cells.
				// They must never panic or return data from another shared string.
				// A subsequent valid data row now widens an empty header with a
				// generated name; it must not recover any shared-string value.
				invalidHeader := tc.row == 1 && (len(header) != 1 || header[0] != "Column 1")
				if err != nil || invalidHeader || (tc.row == 2 && len(row) != 0) {
					t.Fatalf("invalid shared string index %d: header=%v row=%v err=%v", tc.index, header, row, err)
				}
				return
			}
			if err != nil || !ok || len(header) != 1 || header[0] != "header" || len(row) != 1 || row[0] != "value" {
				t.Fatalf("valid workbook: header=%v row=%v ok=%v err=%v", header, row, ok, err)
			}
		})
	}
}

// GHSA-5h23-36rv-pm65: GetStyle must ignore negative font, fill and border IDs
// from a workbook instead of indexing their tables. Check the dependency API
// directly so this regression does not pass solely because Novera's streaming
// reader currently avoids style extraction.
func TestXLSXNegativeStyleIndicesAreValidated(t *testing.T) {
	for _, tc := range []struct {
		name  string
		attrs string
	}{
		{name: "valid", attrs: `fontId="0" fillId="0" borderId="0"`},
		{name: "negative_font", attrs: `fontId="-1" fillId="0" borderId="0"`},
		{name: "negative_fill", attrs: `fontId="0" fillId="-1" borderId="0"`},
		{name: "negative_border", attrs: `fontId="0" fillId="0" borderId="-1"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := workbookWithStyleIndices(t, tc.attrs)
			book, err := openWorkbookWithLimits(path, maxXlsxBytes, maxXlsxUncompressedBytes, maxXlsxXMLMemoryBytes)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = book.Close() })
			styleID, err := book.GetCellStyle("Sheet1", "A2")
			if err != nil || styleID != 1 {
				t.Fatalf("fixture style ID = %d, err = %v; want 1", styleID, err)
			}
			style, err := book.GetStyle(styleID)
			if err != nil || style == nil {
				t.Fatalf("style with %s: style=%v err=%v", tc.attrs, style, err)
			}
			header, iter, err := openTableIter(path, filepath.Base(path), "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(iter.close)
			row, ok, err := iter.next()
			if err != nil || !ok || len(header) != 1 || header[0] != "header" || len(row) != 1 || row[0] != "value" {
				t.Fatalf("styled workbook: header=%v row=%v ok=%v err=%v", header, row, ok, err)
			}
		})
	}
}

func workbookWithStyleIndices(t *testing.T, attrs string) string {
	t.Helper()
	book := excelize.NewFile()
	defer book.Close()
	for cell, value := range map[string]string{"A1": "header", "A2": "value"} {
		if err := book.SetCellStr("Sheet1", cell, value); err != nil {
			t.Fatal(err)
		}
	}
	styleID, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil || styleID != 1 {
		t.Fatalf("new fixture style ID = %d, err = %v; want 1", styleID, err)
	}
	if err := book.SetCellStyle("Sheet1", "A2", "A2", styleID); err != nil {
		t.Fatal(err)
	}
	source, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(source.Bytes()), int64(source.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	patched := false
	for _, file := range zr.File {
		if file.Name != "xl/styles.xml" {
			if err := zw.Copy(file); err != nil {
				t.Fatal(err)
			}
			continue
		}
		patched = true
		w, err := zw.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		styleXML := fmt.Sprintf(`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts><fills count="1"><fill><patternFill patternType="none"/></fill></fills><borders count="1"><border/></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" %s xfId="0" applyFont="1" applyFill="1" applyBorder="1"/></cellXfs></styleSheet>`, attrs)
		if _, err := io.WriteString(w, styleXML); err != nil {
			t.Fatal(err)
		}
	}
	if !patched {
		t.Fatal("fixture does not contain styles.xml")
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "style-indices.xlsx")
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func workbookWithSharedStringIndex(t *testing.T, row, index int, spilled bool) string {
	t.Helper()
	book := excelize.NewFile()
	defer book.Close()
	if err := book.SetCellStr("Sheet1", "A1", "header"); err != nil {
		t.Fatal(err)
	}
	if err := book.SetCellStr("Sheet1", "A2", "value"); err != nil {
		t.Fatal(err)
	}
	source, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(source.Bytes()), int64(source.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for _, file := range zr.File {
		if file.Name != "xl/worksheets/sheet1.xml" && !(spilled && file.Name == "xl/sharedStrings.xml") {
			if err := zw.Copy(file); err != nil {
				t.Fatal(err)
			}
			continue
		}
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if file.Name == "xl/worksheets/sheet1.xml" {
			before := fmt.Sprintf(`<c r="A%d" t="s"><v>%d</v></c>`, row, row-1)
			after := fmt.Sprintf(`<c r="A%d" t="s"><v>%d</v></c>`, row, index)
			if !bytes.Contains(data, []byte(before)) {
				t.Fatalf("fixture does not contain expected shared-string cell %q", before)
			}
			data = bytes.Replace(data, []byte(before), []byte(after), 1)
		} else {
			// Legal trailing XML whitespace forces the real >16MiB spill path
			// without creating large cells or changing the shared string table.
			data = append(data, bytes.Repeat([]byte(" "), maxXlsxXMLMemoryBytes)...)
		}
		w, err := zw.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "shared-strings.xlsx")
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
