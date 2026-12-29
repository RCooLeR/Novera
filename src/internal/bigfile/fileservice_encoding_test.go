package bigfile

import (
	"errors"
	"os"
	"strings"
	"testing"

	"novera/internal/bigfile/document"
	"novera/internal/bigfile/encodingx"
)

func TestViewerEncodingControlsDisplaySearchAndApproval(t *testing.T) {
	const prefix = "INSERT INTO messages VALUES ('"
	const term = "Привіт"
	raw, err := encodingx.EncodeString("Windows-1251", prefix+term+"');")
	if err != nil {
		t.Fatal(err)
	}
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := writeTempFile(t, "messages.sql", raw)
	m, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.EncodingConfidence <= 0 || m.EncodingOverride != "" || m.HasBOM || m.Editable {
		t.Fatalf("initial metadata = %+v", m)
	}
	id := m.FileID
	request, err := s.BeginSearchRequest(id)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := s.SetViewerEncoding(id, m.Generation, "Windows-1251")
	if err != nil {
		t.Fatal(err)
	}
	if selected.Generation != m.Generation+1 || selected.Encoding != "Windows-1251" || selected.EncodingOverride != selected.Encoding ||
		selected.EncodingConfidence != m.EncodingConfidence || selected.Editable {
		t.Fatalf("overridden metadata = %+v", selected)
	}
	if _, err := s.FindNextRequest(request, term, 0, false, true, false); err == nil {
		t.Fatal("superseded search capability survived the change")
	}
	page, err := s.GetWindow(id, 0, 1024)
	if err != nil || !strings.Contains(page.Text, term) {
		t.Fatalf("view = %q, %v", page.Text, err)
	}
	hit, err := findNextOwned(t, s, id, term, 0, false, true, false)
	if err != nil || !hit.Found || hit.Offset != int64(len(prefix)) || hit.Length != 6 {
		t.Fatalf("search = %+v, %v", hit, err)
	}
	if _, err := s.SetViewerEncoding(id, m.Generation, ""); err == nil {
		t.Fatal("stale request reset a newer viewer")
	}
	refreshed, err := s.RefreshFile(id)
	if err != nil || refreshed.EncodingOverride != "Windows-1251" {
		t.Fatalf("refresh = %+v, %v", refreshed, err)
	}
	utf, err := s.SetViewerEncoding(id, refreshed.Generation, "UTF-8")
	if err != nil || utf.Editable {
		t.Fatalf("UTF-8 override = %+v, %v", utf, err)
	}
	if _, err := s.PrepareEditSession(id); !errors.Is(err, errViewerEncodingOverride) {
		t.Fatalf("editing override = %v", err)
	}
	f, ok := s.reg.Get(id)
	if !ok {
		t.Fatal("missing override session")
	}
	for _, err := range []error{validateSQLSource(f), validateSQLReplaceCapability(f), requireCSVTransformEncoding(f)} {
		if !errors.Is(err, errViewerEncodingOverride) {
			t.Errorf("transform guard = %v", err)
		}
	}
	f.Release()
	auto, err := s.SetViewerEncoding(id, utf.Generation, "")
	if err != nil || auto.EncodingOverride != "" || auto.Encoding != m.Encoding {
		t.Fatalf("automatic detection = %+v, %v", auto, err)
	}
}

func TestViewerEncodingRejectsSharedAndEditedSessions(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := writeTempFile(t, "source.txt", []byte("alpha\n"))
	m, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reject := func() {
		t.Helper()
		if _, err := s.SetViewerEncoding(m.FileID, m.Generation, "Windows-1252"); err == nil {
			t.Fatal("unsafe encoding change succeeded")
		}
		if !s.reg.IsCurrentGeneration(m.FileID, m.Generation) {
			t.Fatal("refusal disturbed the existing file generation")
		}
	}
	reject()
	if err := s.CloseFile(other.FileID); err != nil {
		t.Fatal(err)
	}
	prepareEditSessionForTest(t, s, m.FileID)
	reject()
	if _, err := s.StageEdit(m.FileID, 0, 5, "ALPHA"); err != nil {
		t.Fatal(err)
	}
	reject()
	if page, err := s.GetEditWindow(m.FileID, 0, 1024); err != nil || page.Text != "ALPHA\n" {
		t.Fatalf("staged text = %q, %v", page.Text, err)
	}
}

func TestViewerEncodingPreservesBOMAndSourceIdentity(t *testing.T) {
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	path := writeTempFile(t, "source.txt", append(encodingx.BOMBytes("UTF-8"), []byte("text")...))
	m, err := s.OpenFile(path)
	if err != nil || !m.HasBOM {
		t.Fatalf("BOM detection = %+v, %v", m, err)
	}
	searchID, err := s.BeginSearchRequest(m.FileID)
	if err != nil {
		t.Fatal(err)
	}
	for _, choice := range []string{"Windows-1252", "UTF-16BE", "unrecognized"} {
		if _, err := s.SetViewerEncoding(m.FileID, m.Generation, choice); err == nil {
			t.Fatalf("BOM conflict accepted for %q", choice)
		}
	}
	if hit, err := s.FindNextRequest(searchID, "text", 0, false, true, false); err != nil || !hit.Found {
		t.Fatalf("incompatible choice disturbed a pending search: %+v, %v", hit, err)
	}
	selected, err := s.SetViewerEncoding(m.FileID, m.Generation, "UTF-8")
	if err != nil || !selected.HasBOM {
		t.Fatalf("compatible override = %+v, %v", selected, err)
	}
	if err := os.WriteFile(path, append(encodingx.BOMBytes("UTF-16LE"), 'x', 0), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetViewerEncoding(m.FileID, selected.Generation, ""); !errors.Is(err, document.ErrSourceChanged) {
		t.Fatalf("stale source change = %v", err)
	}
	refreshed, err := s.RefreshFile(m.FileID)
	if err != nil || refreshed.Encoding != "UTF-16LE" || refreshed.EncodingOverride != "" {
		t.Fatalf("incompatible override survived refresh: %+v, %v", refreshed, err)
	}
}

func TestViewerEncodingResolvesAmbiguousUTF16(t *testing.T) {
	raw := []byte{0x4E, 0x9F, 0x4F, 0x9E, 0x50, 0x9D, 0x51, 0x9C, 0x52, 0x9B, 0x53, 0x9A, 0x54, 0x99, 0x55, 0x98}
	s := NewFileService()
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	m, err := s.OpenFile(writeTempFile(t, "ambiguous.txt", raw))
	if err != nil || !m.EncodingRequiresConfirmation {
		t.Fatalf("ambiguous detection = %+v, %v", m, err)
	}
	for _, choice := range []string{"UTF-16LE", "UTF-16BE"} {
		m, err = s.SetViewerEncoding(m.FileID, m.Generation, choice)
		if err != nil || m.EncodingRequiresConfirmation || m.EncodingOverride != choice {
			t.Fatalf("explicit choice = %+v, %v", m, err)
		}
		page, err := s.GetWindow(m.FileID, 0, 1024)
		if err != nil || page.Text != encodingx.DecodeBytesBestEffort(choice, raw) {
			t.Fatalf("%s page = %q, %v", choice, page.Text, err)
		}
	}
}
