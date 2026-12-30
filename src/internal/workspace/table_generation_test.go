package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTableSortRequiresAllMatchingRows(t *testing.T) {
	res := tableResult{columns: []string{"id"}, rows: [][]string{{"2"}, {"1"}}, capped: true}
	for _, reason := range []string{"row-count budget", "retained-byte budget"} {
		res.capReason = reason
		if err := res.sort(TableQuery{SortCol: 0}); err == nil || res.rows[0][0] != "2" {
			t.Fatalf("sorted an incomplete result at %s", reason)
		}
		if err := res.sort(TableQuery{SortCol: -1}); err != nil {
			t.Fatal(err)
		}
	}
	res.capped = false
	if err := res.sort(TableQuery{SortCol: 0}); err != nil || res.rows[0][0] != "1" {
		t.Fatalf("complete result = %v, %v", res.rows, err)
	}
}

func TestStaleTableCacheInstallCannotOverwriteCurrentWorkspace(t *testing.T) {
	rootA := tableGenerationWorkspace(t, "a.csv", "id,name\n1,Ada\n")
	rootB := tableGenerationWorkspace(t, "b.csv", "id,name\n2,Grace\n")

	s := New()
	if _, err := s.Open(rootA); err != nil {
		t.Fatal(err)
	}
	oldRoot, oldGeneration := s.workspaceSnapshot()

	if _, err := s.Open(rootB); err != nil {
		t.Fatal(err)
	}
	currentRoot, currentGeneration := s.workspaceSnapshot()
	currentResult := &tableResult{key: "workspace-b"}
	currentIndex := &tableIndex{key: "workspace-b"}
	if err := s.installTableResult(currentRoot, currentGeneration, currentResult); err != nil {
		t.Fatal(err)
	}
	if err := s.installTableIndex(currentRoot, currentGeneration, currentIndex); err != nil {
		t.Fatal(err)
	}

	if err := s.installTableResult(oldRoot, oldGeneration, &tableResult{key: "workspace-a"}); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("stale result install error = %v, want ErrWorkspaceChanged", err)
	}
	if err := s.installTableIndex(oldRoot, oldGeneration, &tableIndex{key: "workspace-a"}); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("stale index install error = %v, want ErrWorkspaceChanged", err)
	}

	s.tableMu.Lock()
	defer s.tableMu.Unlock()
	if s.tableCache != currentResult {
		t.Fatalf("table result = %#v, want current workspace result", s.tableCache)
	}
	if s.tableIdx != currentIndex {
		t.Fatalf("table index = %#v, want current workspace index", s.tableIdx)
	}
}

func TestStaleTableBrowseCannotReplaceCurrentWorkspaceCursor(t *testing.T) {
	rootA := tableGenerationWorkspace(t, "table.csv", "id,name\n1,Ada\n")
	rootB := tableGenerationWorkspace(t, "table.csv", "id,name\n2,Grace\n3,Linus\n")

	s := New()
	t.Cleanup(s.Close)
	if _, err := s.Open(rootA); err != nil {
		t.Fatal(err)
	}
	oldRoot, oldGeneration := s.workspaceSnapshot()
	oldAbs := filepath.Join(rootA, "table.csv")

	if _, err := s.Open(rootB); err != nil {
		t.Fatal(err)
	}
	page, err := s.QueryTable(t.Context(), "table.csv", TableQuery{Limit: 1, SortCol: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 || page.Rows[0][1] != "Grace" {
		t.Fatalf("current workspace page = %#v", page.Rows)
	}
	s.tableMu.Lock()
	currentCursor := s.browseCur
	s.tableMu.Unlock()
	if currentCursor == nil {
		t.Fatal("expected current workspace browse cursor")
	}

	_, err = s.tableBrowse(t.Context(), oldRoot, oldGeneration, oldAbs, "table.csv", "", 0, 1, TablePage{})
	if !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("stale browse error = %v, want ErrWorkspaceChanged", err)
	}
	s.tableMu.Lock()
	defer s.tableMu.Unlock()
	if s.browseCur != currentCursor {
		t.Fatal("stale browse replaced the current workspace cursor")
	}
}

func TestCloseTableReleasesOnlyCurrentReader(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	first := tableGenerationWorkspace(t, "table.csv", "id\n1\n2\n3\n")
	second := tableGenerationWorkspace(t, "table.csv", "id\n4\n5\n6\n")
	read := func(root string, offset int) string {
		t.Helper()
		if root != "" {
			if _, err := s.Open(root); err != nil {
				t.Fatal(err)
			}
		}
		page, err := s.QueryTable(t.Context(), "table.csv", TableQuery{Offset: offset, Limit: 1, SortCol: -1})
		if err != nil || page.ReaderID == "" {
			t.Fatalf("page: %+v, %v", page, err)
		}
		return page.ReaderID
	}
	old := read(first, 0)
	next := read(second, 0)
	current := read("", 1)
	s.CloseTable("table.csv", old)
	s.CloseTable("table.csv", next)
	s.CloseTable("other.csv", current)
	if s.browseCur == nil || s.browseCur.readerID != current {
		t.Fatal("stale or unrelated close released the current cursor")
	}
	s.CloseTable("table.csv", current)
	s.CloseTable("table.csv", current)
	if s.browseCur != nil {
		t.Fatal("cursor still retained after close")
	}
	if err := os.Rename(filepath.Join(second, "table.csv"), filepath.Join(second, "released.csv")); err != nil {
		t.Fatalf("file remains locked after close: %v", err)
	}
}

func TestTableSortPreciseAndColumnsTruncated(t *testing.T) {
	for _, pair := range [][2]string{{"9007199254740992", "9007199254740993"}, {"-0.0000000000000000123", "-0.0000000000000000122"}, {"-10", "-2"}, {"007", "1"}, {"010", "2"}} {
		if compareCells(pair[0], pair[1]) >= 0 || compareCells(pair[1], pair[0]) <= 0 {
			t.Errorf("wrong order for %q", pair)
		}
	}
	if compareCells("-0.0", "0") != 0 || compareCells("2.100", "2.1") != 0 {
		t.Fatal("equivalent decimal values compared differently")
	}
	s := New()
	t.Cleanup(s.Close)
	root := tableGenerationWorkspace(t, "table.csv", "id,name\n1,Ada,omitted\n2,Grace\n")
	if _, err := s.Open(root); err != nil {
		t.Fatal(err)
	}
	for _, col := range []int{-1, 0} {
		page, err := s.QueryTable(t.Context(), "table.csv", TableQuery{SortCol: col})
		if err != nil || !page.ColumnsTruncated {
			t.Errorf("missing column warning for sort %d: %+v %v", col, page, err)
		}
	}
}

func tableGenerationWorkspace(t *testing.T, name, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}
