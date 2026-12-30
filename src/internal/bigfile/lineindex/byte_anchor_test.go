package lineindex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestByteAnchorsBoundLongRecordLookups(t *testing.T) {
	const width = 600 << 10
	data := strings.Repeat(strings.Repeat("a", width-1)+"\n", 8)
	idx := NewForSize(int64(len(data)))
	if err := idx.Build(context.Background(), strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	snapshot := idx.Snapshot()
	if len(snapshot.Entries) != 1 {
		t.Fatal("regular anchor stride changed")
	}
	restored := NewForSize(int64(len(data)))
	if err := restored.RestoreSnapshotOwned(snapshot); err != nil {
		t.Fatal(err)
	}
	for _, index := range []*Index{idx, restored} {
		if entry, ok := index.ApproxLineToOffset(7); !ok || entry.Line != 7 || entry.Offset != 6*width {
			t.Fatalf("by line: %+v", entry)
		}
		if entry, ok := index.FloorOffsetEntry(6*width + 1); !ok || entry.Line != 7 || entry.Offset != 6*width {
			t.Fatalf("by offset: %+v", entry)
		}
		if entry, ok := index.FloorOffsetEntry(1); !ok || entry.Line != 1 {
			t.Fatalf("before extra anchors: %+v", entry)
		}
	}
	encoded, err := json.Marshal(idx.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var cache Snapshot
	if err := json.Unmarshal(encoded, &cache); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSnapshot(cache, int64(len(data))); err != nil || len(cache.byteEntries) != 0 {
		t.Fatalf("cache changed: %v", err)
	}
}

func TestByteAnchorsShareFixedBudget(t *testing.T) {
	for _, size := range []int64{1, 1 << 20, 1 << 30, 10 << 30, 300 << 30, 1 << 50, 1<<63 - 1} {
		index := NewForSize(size)
		if entries := 1 + size/index.EveryLines + size/index.byteStride; entries > MaxIndexEntries {
			t.Fatalf("%d bytes permit %d entries", size, entries)
		}
		if size <= 300<<30 && index.byteStride > 2<<20 {
			t.Fatalf("excessive interval %d", index.byteStride)
		}
	}
}

func TestByteAnchorsPreserveRegularStride(t *testing.T) {
	data := strings.Repeat("x", 600<<10) + strings.Repeat("\n", 2*int(defaultEveryLines))
	idx := NewForSize(int64(len(data)))
	if err := idx.Build(t.Context(), strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	snapshot := idx.Snapshot()
	if err := ValidateSnapshot(snapshot, int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Entries) != 3 || len(snapshot.byteEntries) != 1 || snapshot.byteEntries[0].Line != 2 {
		t.Fatalf("unexpected anchors: %+v", snapshot)
	}
}
