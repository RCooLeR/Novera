package bigfile

import (
	"strings"
	"testing"
)

func TestViewerSearchBoundaries(t *testing.T) {
	svc := NewFileService()
	data := strings.Repeat("界", 200) + "  marker  " + strings.Repeat("界", 200)
	meta, err := svc.OpenFile(writeTempFile(t, "large.txt", []byte(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.CloseFile(meta.FileID)
	request := func() string {
		id, err := svc.BeginSearchRequest(meta.FileID)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, regex := range []bool{false, true} {
		hit, err := svc.FindPrevRequest(request(), "marker", 0, regex, true, false)
		if err != nil || hit.Found {
			t.Fatalf("unexpected wrap at byte zero: %+v, %v", hit, err)
		}
		for _, limit := range []int{1, 2} {
			result, err := svc.SearchAllRequest(request(), "  ", regex, true, false, limit)
			if err != nil || len(result.Hits) != limit || result.Truncated != (limit == 1) {
				t.Fatalf("limit %d: %+v, %v", limit, result, err)
			}
			if !result.Hits[0].Approximate || !strings.Contains(result.Hits[0].Preview, "界") {
				t.Fatalf("unexpected preview: %+v", result.Hits[0])
			}
		}
	}
	page, err := svc.GetNextWindow(meta.FileID, 600, 512)
	if err != nil || !page.ContinuesLine {
		t.Fatalf("continuation missing: %+v, %v", page, err)
	}
}
