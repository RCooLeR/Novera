package search

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type shortRegexReaderAt struct{ size int64 }

func (r shortRegexReaderAt) Size() int64 { return r.size }
func (shortRegexReaderAt) ReadAt([]byte, int64) (int, error) {
	return 0, io.EOF
}

func TestWideRegexpReaderCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	re := regexp.MustCompile("[a-z]{1,1000}#")
	find := regexpMatcher(ctx, re, 1001)
	data := []byte("界abc#")
	if got := find(data); !slices.Equal(got, []int{3, 7}) {
		t.Fatalf("byte range = %v", got)
	}
	cancel()
	if got := find(data); got != nil {
		t.Fatalf("cancelled matcher returned %v", got)
	}
}

func TestWideLiteralPrefixWithCancellableReader(t *testing.T) {
	data := append(bytes.Repeat([]byte("x"), 510), []byte("ERR-not-a-hit ERR-123 timeout")...)
	src := memReaderAt{data: data}
	re := regexp.MustCompile("ERR-[0-9]{3}.{0,40}timeout")
	for _, backward := range []bool{false, true} {
		results, err := CollectRegexp(t.Context(), src, []byte(re.String()), RegexOptions{ChunkSize: 512, MaxMatchWindow: 512, MaxHits: 1, Backward: backward}, 0)
		if err != nil || len(results) != 1 || results[0].Offset != 524 || results[0].Length != 15 {
			t.Fatalf("backward=%t hits: %+v, %v", backward, results, err)
		}
	}
}

func TestFoldedWholeWordAtChunkEdges(t *testing.T) {
	src := memReaderAt{data: []byte("Ωé éΩ é\u0301 É éΩ")}
	for _, backward := range []bool{false, true} {
		for chunk := 4; chunk < 18; chunk++ {
			results, err := CollectRegexp(t.Context(), src, []byte("é"), RegexOptions{WholeWord: true, CaseInsensitive: true, MaxHits: 2, ChunkSize: chunk, Backward: backward}, 0)
			if err != nil || len(results) != 1 || results[0].Offset != int64(bytes.Index(src.data, []byte("É"))) {
				t.Fatalf("chunk=%d backward=%t hits: %+v, %v", chunk, backward, results, err)
			}
		}
	}
}

func TestFoldedSearchMatchesWholeStream(t *testing.T) {
	for _, tc := range []struct {
		expr string
		text string
	}{
		{"(?i)note-[0-9]{2,4}", "NOTE-9. NoTe-1234\xffnote-22nOtE-440"},
		{"(?i)(alpha)(b|bc)", "ALPHAxAlphabcalphab"},
		{"(?i)token", "toKen and TOKEN"},
		{"(?i)issue", "iſſue ISSUE"},
		{"(?i)ſign", "SIGN ſign"},
		{"(?i)(?:ab|cd)-x", "cd-Xab-X"},
		{"(?i)aaax?", "aAAaAaXaaaxAaA"},
		{"(?i:go)-[A-Z]", "go-aGo-ZGO-A"},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			re := regexp.MustCompile(tc.expr)
			src := memReaderAt{data: bytes.Repeat([]byte(tc.text+"!"), 3)}
			var want []Match
			for _, loc := range re.FindAllIndex(src.data, -1) {
				want = append(want, Match{Offset: int64(loc[0]), Length: loc[1] - loc[0]})
			}
			for _, backward := range []bool{false, true} {
				find := FindRegexp
				if backward {
					find = FindRegexpBackward
					slices.Reverse(want)
				}
				const window = 10
				for chunk := window; chunk <= len(src.data); chunk++ {
					var got []Match
					err := find(t.Context(), src, re, RegexOptions{ChunkSize: chunk, MaxMatchWindow: window}, func(m Match) error {
						got = append(got, m)
						return nil
					})
					if err != nil || !slices.Equal(got, want) {
						t.Fatalf("backward=%t chunk %d: got %+v, err %v, want %+v", backward, chunk, got, err, want)
					}
				}
			}
		})
	}
}

func TestFindRegexpRejectsUnexpectedShortSource(t *testing.T) {
	re, err := CompileRegexpForTesting([]byte("x"), false)
	if err != nil {
		t.Fatal(err)
	}
	r := shortRegexReaderAt{size: 1024}
	if err := FindRegexp(context.Background(), r, re, RegexOptions{}, func(Match) error { return nil }); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("forward error = %v, want io.ErrUnexpectedEOF", err)
	}
	if err := FindRegexpBackward(context.Background(), r, re, RegexOptions{}, func(Match) error { return nil }); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("backward error = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestCollectRegexpResultsWithPreview(t *testing.T) {
	r := memReaderAt{data: []byte("alpha h.llo bravo\ncharlie heLLo delta")}

	results, err := CollectRegexp(context.Background(), r, []byte("h.llo"), RegexOptions{
		ChunkSize:       8,
		MaxHits:         10,
		CaseInsensitive: true,
		MaxMatchWindow:  8,
	}, 6)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("len(results) = %d, want 2", len(results))
	}
	if results[0].Offset != 6 || results[0].Length != 5 {
		t.Fatalf("first match = %#v", results[0].Match)
	}
	if results[0].Preview != "alpha h.llo bravo" {
		t.Fatalf("first preview = %q", results[0].Preview)
	}
	if results[1].Offset != 26 {
		t.Fatalf("second offset = %d, want 26", results[1].Offset)
	}
}

func TestFindRegexpBoundaryAcrossChunks(t *testing.T) {
	r := memReaderAt{data: []byte("abcxxheLLo")}
	re, err := CompileRegexpForTesting([]byte("h.llo"), true)
	if err != nil {
		t.Fatal(err)
	}

	var offsets []int64
	err = FindRegexp(context.Background(), r, re, RegexOptions{
		ChunkSize:      8,
		MaxMatchWindow: 8,
	}, func(m Match) error {
		offsets = append(offsets, m.Offset)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offsets) != 1 || offsets[0] != 5 {
		t.Fatalf("offsets = %#v, want [5]", offsets)
	}
}

func TestFindRegexpBackwardOrder(t *testing.T) {
	r := memReaderAt{data: []byte("alpha hello bravo hxllo charlie")}
	re, err := CompileRegexpForTesting([]byte("h.llo"), false)
	if err != nil {
		t.Fatal(err)
	}

	var offsets []int64
	err = FindRegexpBackward(context.Background(), r, re, RegexOptions{
		ChunkSize:      8,
		MaxMatchWindow: 8,
	}, func(m Match) error {
		offsets = append(offsets, m.Offset)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{18, 6}
	if len(offsets) != len(want) {
		t.Fatalf("offsets = %#v, want %#v", offsets, want)
	}
	for i := range want {
		if offsets[i] != want[i] {
			t.Fatalf("offsets = %#v, want %#v", offsets, want)
		}
	}
}

func TestFindRegexpBackwardDenseMaxOneRetainsOnlyNearestMatch(t *testing.T) {
	const size = 256 * 1024
	r := memReaderAt{data: bytes.Repeat([]byte("a"), size)}
	re, err := CompileRegexpForTesting([]byte("a"), false)
	if err != nil {
		t.Fatal(err)
	}
	var offsets []int64
	err = FindRegexpBackward(context.Background(), r, re, RegexOptions{
		ChunkSize:      size,
		MaxMatchWindow: 1,
		MaxHits:        1,
	}, func(m Match) error {
		offsets = append(offsets, m.Offset)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offsets) != 1 || offsets[0] != size-1 {
		t.Fatalf("offsets = %#v, want [%d]", offsets, size-1)
	}
}

func TestFindRegexpRejectsEmptyMatchPatterns(t *testing.T) {
	if _, err := CompileRegexpForTesting([]byte("a*"), false); err == nil {
		t.Fatal("expected empty-match regex rejection")
	}
}

func TestCollectRegexpRejectsEmptyMatchPatterns(t *testing.T) {
	r := memReaderAt{data: []byte("hello")}
	if _, err := CollectRegexp(context.Background(), r, []byte(`\b`), RegexOptions{}, 8); err == nil {
		t.Fatal("expected empty-match regex rejection")
	}
}

func TestFindRegexpProgressAndMaxHits(t *testing.T) {
	r := memReaderAt{data: []byte("ab1 ab2 ab3")}
	re, err := CompileRegexpForTesting([]byte("ab[0-9]"), false)
	if err != nil {
		t.Fatal(err)
	}

	var progress []Progress
	var offsets []int64
	err = FindRegexp(context.Background(), r, re, RegexOptions{
		ChunkSize:      4,
		MaxHits:        2,
		MaxMatchWindow: 4,
		Progress: func(p Progress) {
			progress = append(progress, p)
		},
	}, func(m Match) error {
		offsets = append(offsets, m.Offset)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offsets) != 2 {
		t.Fatalf("offsets = %#v, want 2 matches", offsets)
	}
	if len(progress) == 0 {
		t.Fatal("expected progress callbacks")
	}
	if got := progress[len(progress)-1].Matches; got != 2 {
		t.Fatalf("progress matches = %d, want 2", got)
	}
}

func TestForwardRegexDoesNotSplitRunes(t *testing.T) {
	re, err := CompileRegexpForTesting([]byte(`[^\p{L}]`), false)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("абвг漢字𐐀!\xff")
	for chunk := 4; chunk <= len(data); chunk++ {
		var hits []Match
		err := FindRegexp(t.Context(), memReaderAt{data: data}, re,
			RegexOptions{ChunkSize: chunk, MaxMatchWindow: 5}, func(m Match) error {
				hits = append(hits, m)
				return nil
			})
		if err != nil || len(hits) != 2 || hits[0].Offset != int64(len(data)-2) || hits[1].Offset != int64(len(data)-1) {
			t.Fatalf("chunk %d: got %+v, err %v", chunk, hits, err)
		}
	}
}

func TestFindRegexpReadsOneWindowPerChunk(t *testing.T) {
	r := &countingReaderAt{data: []byte("ab1 ab2 ab3")}
	re, err := CompileRegexpForTesting([]byte("ab[0-9]"), false)
	if err != nil {
		t.Fatal(err)
	}

	err = FindRegexp(context.Background(), r, re, RegexOptions{
		ChunkSize:      4,
		MaxMatchWindow: 4,
	}, func(Match) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.reads != 3 {
		t.Fatalf("ReadAt calls = %d, want one window read per chunk (3)", r.reads)
	}
}

func TestFindRegexpBackwardReadsOneWindowPerChunk(t *testing.T) {
	r := &countingReaderAt{data: []byte("ab1 ab2 ab3")}
	re, err := CompileRegexpForTesting([]byte("ab[0-9]"), false)
	if err != nil {
		t.Fatal(err)
	}

	err = FindRegexpBackward(context.Background(), r, re, RegexOptions{
		ChunkSize:      4,
		MaxMatchWindow: 4,
	}, func(Match) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.reads != 3 {
		t.Fatalf("ReadAt calls = %d, want one window read per chunk (3)", r.reads)
	}
}

func TestInteractiveWideRegexReportsProgressBeforeTheFirstMiB(t *testing.T) {
	r := memReaderAt{data: []byte(strings.Repeat(".", firstFindChunk-1) + "XYZ" + strings.Repeat(".", firstFindChunk-1))}
	for _, backward := range []bool{false, true} {
		var progress []Progress
		hits, err := CollectRegexp(t.Context(), r, []byte("XYZ.{0,200}"), RegexOptions{
			MaxHits: 1, Backward: backward,
			Progress: func(p Progress) { progress = append(progress, p) },
		}, 0)
		if err != nil || len(hits) != 1 || hits[0].Offset != firstFindChunk-1 || hits[0].Length != 203 {
			t.Fatalf("backward=%t: hits %v, err %v", backward, hits, err)
		}
		if backward && (len(progress) == 0 || progress[0].BytesProcessed != firstFindChunk || progress[0].OverlapBytes != 803) {
			t.Fatalf("backward progress %+v", progress)
		}
	}
}

type countingReaderAt struct {
	data  []byte
	reads int
}

func (r *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	r.reads++
	if off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(p, r.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (r *countingReaderAt) Size() int64 {
	return int64(len(r.data))
}
