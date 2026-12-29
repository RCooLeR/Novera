package nativedialog

import (
	"errors"
	"testing"
)

func TestSelection(t *testing.T) {
	failure := errors.New("native dialog unavailable")
	for _, tc := range []struct {
		path    string
		err     error
		want    string
		wantErr error
	}{
		{"chosen.csv", nil, "chosen.csv", nil},
		{"", nil, "", nil},
		{"suggestion.csv", errors.New("cancelled by user"), "", nil},
		{"suggestion.csv", failure, "", failure},
	} {
		path, err := Selection(tc.path, tc.err)
		if path != tc.want || !errors.Is(err, tc.wantErr) {
			t.Errorf("Selection returned %q, %v", path, err)
		}
	}
}
