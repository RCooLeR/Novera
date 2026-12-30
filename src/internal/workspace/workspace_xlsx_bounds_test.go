package workspace

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestWorkbookArchiveBoundsPartsAndXMLComplexity(t *testing.T) {
	limits := workbookArchiveLimits{
		bytes: 4096, entries: 8, metadataBytes: 256, sharedStringBytes: 512, worksheetBytes: 1024,
		metadataComplexity: 12, worksheetComplexity: 24, totalComplexity: 30, depth: 4,
	}
	for _, tc := range []struct {
		name, part, content, want string
	}{
		{"styles bytes", "xl/styles.xml", `<styleSheet>` + strings.Repeat(" ", 256) + `</styleSheet>`, "part limit"},
		{"workbook bytes", "xl/workbook.xml", `<workbook>` + strings.Repeat(" ", 256) + `</workbook>`, "part limit"},
		{"theme bytes", "xl/theme/theme1.xml", `<theme>` + strings.Repeat(" ", 256) + `</theme>`, "part limit"},
		{"calculation chain bytes", "xl/calcChain.xml", `<calcChain>` + strings.Repeat(" ", 256) + `</calcChain>`, "part limit"},
		{"shared string bytes", "xl/sharedStrings.xml", `<sst>` + strings.Repeat(" ", 512) + `</sst>`, "part limit"},
		{"worksheet bytes", "xl/worksheets/sheet1.xml", `<worksheet>` + strings.Repeat(" ", 1024) + `</worksheet>`, "part limit"},
		{"style records", "xl/styles.xml", `<styleSheet><cellXfs>` + strings.Repeat(`<xf/>`, 11) + `</cellXfs></styleSheet>`, "complexity limit"},
		{"shared string runs", "xl/sharedStrings.xml", `<sst>` + strings.Repeat(`<si><t>x</t></si>`, 6) + `</sst>`, "complexity limit"},
		{"attributes", "xl/styles.xml", `<styleSheet><xf a="1" b="2" c="3" d="4"/><xf a="1" b="2" c="3" d="4"/><xf/><xf/></styleSheet>`, "complexity limit"},
		{"nested XML", "xl/styles.xml", `<a><b><c><d><e/></d></c></b></a>`, "depth limit"},
		{"malformed XML", "xl/styles.xml", `<styleSheet><xf></styleSheet>`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := workbookArchiveFixture(t, map[string]string{tc.part: tc.content})
			err := validateWorkbookArchiveWithLimits(archive, limits)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want rejection containing %q", err, tc.want)
			}
		})
	}
	// Separate parts may each be valid but collectively exceed the object budget.
	archive := workbookArchiveFixture(t, map[string]string{
		"xl/styles.xml":        `<a>` + strings.Repeat(`<b/>`, 10) + `</a>`,
		"xl/sharedStrings.xml": `<a>` + strings.Repeat(`<b/>`, 10) + `</a>`,
		"xl/workbook.xml":      `<a>` + strings.Repeat(`<b/>`, 10) + `</a>`,
	})
	if err := validateWorkbookArchiveWithLimits(archive, limits); err == nil || !strings.Contains(err.Error(), "complexity limit") {
		t.Fatalf("aggregate XML complexity error = %v", err)
	}
	archive = workbookArchiveFixture(t, map[string]string{"xl/styles.xml": `<styleSheet><cellXfs><xf/></cellXfs></styleSheet>`, "xl/sharedStrings.xml": `<sst><si><t>value</t></si></sst>`})
	if err := validateWorkbookArchiveWithLimits(archive, limits); err != nil {
		t.Fatalf("valid bounded style and shared-string parts: %v", err)
	}
}

func workbookArchiveFixture(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for name, content := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func TestWorkbookPreflightAcceptsValidSpreadsheet(t *testing.T) {
	book := excelize.NewFile()
	defer book.Close()
	for cell, value := range map[string]string{"A1": "name", "B1": "count", "A2": "synthetic", "B2": "2"} {
		if err := book.SetCellValue("Sheet1", cell, value); err != nil {
			t.Fatal(err)
		}
	}
	buffer, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateWorkbookArchive(buffer.Bytes(), maxXlsxUncompressedBytes, maxXlsxArchiveEntries); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "valid.xlsx")
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	header, it, err := openTableIter(path, "valid.xlsx", "")
	if err != nil {
		t.Fatal(err)
	}
	defer it.close()
	row, ok, err := it.next()
	if err != nil || !ok || len(header) != 2 || header[0] != "name" || len(row) != 2 || row[0] != "synthetic" {
		t.Fatalf("valid workbook control: header=%v row=%v ok=%v error=%v", header, row, ok, err)
	}
}

func TestWorkbookLeadingRowsDiscoverColumnsWithoutDroppingData(t *testing.T) {
	for _, title := range []bool{false, true} {
		t.Run(fmt.Sprintf("title_%v", title), func(t *testing.T) {
			book := excelize.NewFile()
			defer book.Close()
			if title {
				if err := book.SetCellValue("Sheet1", "A1", "Quarterly report"); err != nil {
					t.Fatal(err)
				}
			}
			for cell, value := range map[string]string{"B2": "second", "C3": "third"} {
				if err := book.SetCellValue("Sheet1", cell, value); err != nil {
					t.Fatal(err)
				}
			}
			root := t.TempDir()
			if err := book.SaveAs(filepath.Join(root, "leading.xlsx")); err != nil {
				t.Fatal(err)
			}
			s := New()
			if _, err := s.Open(root); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(s.Close)
			for _, query := range []TableQuery{{Limit: 1, SortCol: -1}, {Limit: 10, SortCol: 0, SortDir: 1}, {Limit: 10, Filter: "third", SortCol: -1}} {
				page, err := s.QueryTable(t.Context(), "leading.xlsx", query)
				if err != nil {
					t.Fatal(err)
				}
				if len(page.Columns) != 3 || page.Columns[1] != "Column 2" || page.Columns[2] != "Column 3" {
					t.Fatalf("columns = %v", page.Columns)
				}
				if title && page.Columns[0] != "Quarterly report" {
					t.Fatal("title header changed")
				}
				if query.Filter != "" {
					if len(page.Rows) != 1 || page.Rows[0][2] != "third" {
						t.Fatalf("filtered rows = %v", page.Rows)
					}
				} else if query.SortCol == -1 {
					if len(page.Rows) != 1 || page.Rows[0][1] != "second" {
						t.Fatalf("first data row = %v", page.Rows)
					}
					second, err := s.QueryTable(t.Context(), "leading.xlsx", TableQuery{Offset: 1, Limit: 1, SortCol: -1})
					if err != nil || len(second.Rows) != 1 || second.Rows[0][2] != "third" {
						t.Fatalf("replayed next page = %+v, error = %v", second, err)
					}
				} else if len(page.Rows) != 2 {
					t.Fatalf("sorted rows = %v", page.Rows)
				}
			}
		})
	}
}

func TestWorkbookEmptyColumnSampleHasMessage(t *testing.T) {
	book := excelize.NewFile()
	defer book.Close()
	// Data beyond the bounded sample must produce a clear message rather than
	// zero columns with rows and an empty status (an endless loading indicator).
	if err := book.SetCellValue("Sheet1", "B40", "later"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := book.SaveAs(filepath.Join(root, "late.xlsx")); err != nil {
		t.Fatal(err)
	}
	s := New()
	if _, err := s.Open(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, sortCol := range []int{-1, 0} {
		page, err := s.QueryTable(t.Context(), "late.xlsx", TableQuery{Limit: 10, SortCol: sortCol})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Columns) == 0 && page.Message == "" {
			t.Fatal("zero columns had no user-visible message")
		}
	}
}

func TestOpenWorkbookWithLimitsRejectsCompressedAndExpandedBudgets(t *testing.T) {
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	entry, err := zw.Create("[Content_Types].xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(bytes.Repeat([]byte("x"), 1024)); err != nil {
		t.Fatal(err)
	}
	entry, err = zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(bytes.Repeat([]byte("y"), 256)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bomb.xlsx")
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := openWorkbookWithLimits(path, int64(archive.Len()-1), 2048, 128); !errors.Is(err, ErrRawTooLarge) {
		t.Fatalf("compressed budget error = %v, want ErrRawTooLarge", err)
	}
	f, err := openWorkbookWithLimits(path, int64(archive.Len()+1), 512, 128)
	if f != nil {
		_ = f.Close()
	}
	if err == nil {
		t.Fatal("expanded workbook exceeding aggregate unzip budget was accepted")
	}
	if errors.Is(err, ErrRawTooLarge) {
		t.Fatalf("expanded budget test hit the compressed ceiling instead: %v", err)
	}
	if err := validateWorkbookArchive(archive.Bytes(), 2048, 2); err != nil {
		t.Fatalf("bounded archive preflight rejected a valid archive: %v", err)
	}
	if err := validateWorkbookArchive(archive.Bytes(), 2048, 1); err == nil {
		t.Fatal("archive entry-count limit was not enforced")
	}

	// Forge the first central-directory uncompressed size to one byte while its
	// deflate stream still expands to 1024. Preflight must measure the stream and
	// reject the metadata mismatch instead of trusting the smaller header value.
	forged := append([]byte(nil), archive.Bytes()...)
	central := bytes.Index(forged, []byte{'P', 'K', 1, 2})
	if central < 0 || central+28 > len(forged) {
		t.Fatal("test archive has no central-directory entry")
	}
	binary.LittleEndian.PutUint32(forged[central+24:central+28], 1)
	if err := validateWorkbookArchive(forged, 2048, 2); err == nil {
		t.Fatal("archive with forged uncompressed size was accepted")
	}
}
