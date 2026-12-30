package reshape

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"novera/internal/bigfile/plugins/sql/analyze"
)

type cancelOnRead struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelOnRead) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	r.cancel()
	return n, err
}

func TestStreamedFixtureRequiresCompleteVerifiedTail(t *testing.T) {
	const head = "INSERT INTO t VALUES ('safe'),('"
	const end = "x');"
	for _, cancelled := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		var tail io.Reader = strings.NewReader(end[:1])
		want := io.ErrUnexpectedEOF
		if cancelled {
			tail = cancelOnRead{strings.NewReader(end), cancel}
			want = context.Canceled
		}
		sample, rows, err := SampleValuesStatement(ctx, []byte(head), tail, int64(len(head+end)), 1, analyze.MySQLStrings)
		if !errors.Is(err, want) || sample != nil || rows != 0 {
			t.Fatalf("sample=%q, rows=%d, error=%v", sample, rows, err)
		}
	}
}

func TestStreamedFixtureKeepsStandardStringsAndRejectsUnsafeSeams(t *testing.T) {
	const head = "REPLACE INTO t VALUES ('C:\\'),('"
	for _, suffix := range []string{"');", "'),(LAST_INSERT_ID());", "'),(/*!00001 unsafe */1);"} {
		tail := strings.Repeat("x", (64<<10)-32-len(head)-6) + suffix
		sample, rows, err := SampleValuesStatement(t.Context(), []byte(head), strings.NewReader(tail), int64(len(head+tail)), 1, analyze.StandardStrings)
		if suffix == "');" {
			if err != nil || rows != 1 || string(sample) != "REPLACE INTO t VALUES ('C:\\');" {
				t.Fatalf("standard strings: %q %d %v", sample, rows, err)
			}
		} else if !errors.Is(err, ErrUnsupportedInsert) || sample != nil || rows != 0 {
			t.Fatalf("unsafe seam %q: %q, %d, %v", suffix, sample, rows, err)
		}
	}
}
