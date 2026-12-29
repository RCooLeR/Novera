package document

import (
	"os"
	"testing"

	"novera/internal/bigfile/settings"
)

func TestIndexBudgetCountsEntriesAndBytesWithoutDeleting(t *testing.T) {
	t.Setenv(settings.ConfigDirEnv, t.TempDir())
	doc := openDocumentBytes(t, []byte("one\ntwo\n"))
	if err := doc.StartIndexing(t.Context()); err != nil {
		t.Fatal(err)
	}
	existing := indexCachePath(doc.Path())
	data, err := os.ReadFile(existing)
	if err != nil {
		t.Fatal(err)
	}
	next := indexCachePath(doc.Path() + ".next")
	size := int64(len(data))
	for _, tc := range []struct {
		path  string
		slots int
		limit int64
		want  bool
	}{
		{next, 1, size + 1, false},
		{next, 2, size, false},
		{next, 2, size + 1, true},
		{existing, 1, 1, true},
	} {
		got, err := fitsIndexBudget(tc.path, 1, tc.slots, tc.limit)
		if err != nil || got != tc.want {
			t.Fatalf("budget %+v: %v, %v", tc, got, err)
		}
	}
	if after, err := os.ReadFile(existing); err != nil || string(after) != string(data) {
		t.Fatalf("changed existing index: %v", err)
	}
	if err := os.WriteFile(next, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := fitsIndexBudget(next, 1, 2, size+1); err != nil || ok {
		t.Fatalf("admitted overwrite of unrelated file: %v, %v", ok, err)
	}
}
