package artifacts

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRegistryAggregateSourceLimit(t *testing.T) {
	var list []Artifact
	for i := range 5 {
		list = append(list, Artifact{ID: strconv.Itoa(i), Path: "report", Sources: strings.Fields(strings.Repeat("x ", maxRegistrySources/5))})
	}
	data, _ := json.Marshal(list)
	if _, err := parseRegistry(data); err != nil {
		t.Fatal(err)
	}
	list[0].Sources = append(list[0].Sources, "one-more")
	data, _ = json.Marshal(list)
	if _, err := parseRegistry(data); err == nil || !strings.Contains(err.Error(), "source safety limit") {
		t.Fatalf("unexpected registry result: %v", err)
	}
}

func TestStatusSnapshotReusesMissesAndStopsOnSwitch(t *testing.T) {
	ws := &fakeWS{root: t.TempDir()}
	s := New(ws)
	_, status, err := s.loadForStatus()
	if err != nil {
		t.Fatal(err)
	}
	if !s.mu.TryLock() {
		t.Fatal("status scan retains registry lock")
	}
	s.mu.Unlock()
	a := Artifact{Path: "report"}
	if err := status.inspect(&a); err != nil || !a.Missing {
		t.Fatalf("first status: %+v, %v", a, err)
	}
	if err := os.WriteFile(filepath.Join(ws.root, a.Path), []byte("output"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := status.inspect(&a); err != nil || !a.Missing {
		t.Fatalf("memoized status: %+v, %v", a, err)
	}
	ws.root = t.TempDir()
	if err := status.inspect(&a); !errors.Is(err, ErrRegistryConcurrentChange) {
		t.Fatalf("workspace changed: %v", err)
	}
}
