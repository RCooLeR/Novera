package search

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"
)

func BenchmarkFindPlain32MiB(b *testing.B) {
	body := bytes.Repeat([]byte("a"), 32<<20)
	needle := []byte("Novera-needle")
	copy(body[len(body)-len(needle)-1:], needle)
	reader := memReaderAt{data: body}

	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		matches := 0
		err := FindPlain(context.Background(), reader, needle, PlainOptions{ChunkSize: 1 << 20}, func(Match) error {
			matches++
			return nil
		})
		if err != nil {
			b.Fatal(err)
		}
		if matches != 1 {
			b.Fatalf("matches = %d, want 1", matches)
		}
	}
}

func BenchmarkSparseLogSearch(b *testing.B) {
	row := []byte("2026-08-14T09:30:00 INFO worker=3 route=/jobs latency=12ms response=200\n")
	body := bytes.Repeat(row, (8<<20)/len(row))
	const step = 256 << 10
	const marker = "ALERT-123456"
	for i := step; i < len(body); i += step {
		copy(body[i-4:], marker)
	}
	reader := bytes.NewReader(body)
	for _, name := range []string{"FoldedPlain", "Regex", "FoldedRegex", "WideRegex", "FoldedWideRegex"} {
		b.Run(name, func(b *testing.B) {
			pattern := "ALERT-[0-9]{6}"
			if strings.Contains(name, "Wide") {
				// Force the cancellable reader path with a large maximum width.
				pattern += "(?:Z.{0,200})?"
			}
			if strings.HasPrefix(name, "Folded") {
				pattern = "(?i)" + pattern
			}
			re := regexp.MustCompile(pattern)
			b.SetBytes(reader.Size())
			b.ReportAllocs()
			for b.Loop() {
				hits := 0
				emit := func(m Match) error {
					hits++
					if m.Offset != int64(hits*step-4) || m.Length != len(marker) {
						b.Fatalf("unexpected match: %+v", m)
					}
					return nil
				}
				var err error
				if name == "FoldedPlain" {
					err = FindPlain(b.Context(), reader, []byte(marker), PlainOptions{CaseInsensitive: true}, emit)
				} else {
					err = FindRegexp(b.Context(), reader, re, RegexOptions{}, emit)
				}
				if err != nil || hits != len(body)/step {
					b.Fatalf("matches = %d, error = %v", hits, err)
				}
			}
		})
	}
}
