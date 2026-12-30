package artifacts

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestArtifactPathsAndRegistrySizeBoundUntrustedWork(t *testing.T) {
	for _, a := range []Artifact{
		{ID: "deep", Path: strings.Repeat("a/", maxArtifactPathComponents) + "output"},
		{ID: "long", Path: strings.Repeat("x", maxArtifactPathBytes+1)},
		{ID: "source", Path: "output", Sources: []string{strings.Repeat("a/", maxArtifactPathComponents) + "source"}},
	} {
		data, err := json.Marshal([]Artifact{a})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseRegistry(data); err == nil {
			t.Fatal("unbounded artifact path was accepted")
		}
	}
	list := make([]Artifact, maxRegistryArtifacts+1)
	for i := range list {
		list[i] = Artifact{ID: strconv.Itoa(i), Path: "output"}
	}
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseRegistry(data); err == nil {
		t.Fatal("oversized artifact list was accepted")
	}
}

func TestArtifactStatusBudgetPreservesUnknownState(t *testing.T) {
	s := New(fakeWS{root: t.TempDir()})
	_, status, err := s.loadForStatus()
	if err != nil {
		t.Fatal(err)
	}
	status.probesRemaining = 1
	if _, err := status.lookup("first"); err != nil {
		t.Fatal(err)
	}
	if _, err := status.lookup("first"); err != nil {
		t.Fatal("cached path spent another probe:", err)
	}
	a := Artifact{Path: "second"}
	if err := status.inspect(&a); !errors.Is(err, ErrStatusScanBudget) || a.Missing || a.Stale {
		t.Fatalf("budget exhaustion fabricated freshness: %+v %v", a, err)
	}
	status.probesRemaining = 1
	status.deadline = time.Now().Add(-time.Second)
	if _, err := status.lookup("third"); !errors.Is(err, ErrStatusScanBudget) {
		t.Fatalf("expired status scan: %v", err)
	}
	if len(status.files) != 1 {
		t.Fatal("expired scan performed another probe")
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if _, err := s.ListArtifacts(); !errors.Is(err, ErrStatusScanBusy) {
		t.Fatalf("overlapping scan = %v", err)
	}
	if _, err := s.GetArtifact("anything"); !errors.Is(err, ErrStatusScanBusy) {
		t.Fatalf("overlapping artifact lookup = %v", err)
	}
}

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
