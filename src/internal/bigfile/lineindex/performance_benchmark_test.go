package lineindex

import (
	"bytes"
	"context"
	"testing"
)

func BenchmarkBuildViewerIndex16MiB(b *testing.B) {
	for _, fixture := range []struct {
		name  string
		width int
	}{{"Dense", 1}, {"Log", 80}, {"Long", 1 << 20}} {
		b.Run(fixture.name, func(b *testing.B) {
			line := append(bytes.Repeat([]byte("x"), fixture.width-1), '\n')
			body := bytes.Repeat(line, (16<<20)/fixture.width)
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				idx := NewForSize(int64(len(body)))
				if err := idx.Build(b.Context(), bytes.NewReader(body)); err != nil {
					b.Fatal(err)
				}
				if got := idx.Progress(); !got.Done || got.Lines != int64(len(body)/fixture.width) {
					b.Fatalf("index progress: %+v", got)
				}
			}
		})
	}
}

func BenchmarkBuildShortLines16MiB(b *testing.B) {
	line := bytes.Repeat([]byte("x"), 79)
	line = append(line, '\n')
	body := bytes.Repeat(line, (16<<20)/len(line))

	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		idx := New(4096)
		if err := idx.Build(context.Background(), bytes.NewReader(body)); err != nil {
			b.Fatal(err)
		}
		if !idx.Done() {
			b.Fatal("index did not complete")
		}
	}
}

func BenchmarkBuildGiantLine16MiB(b *testing.B) {
	body := bytes.Repeat([]byte("x"), 16<<20)
	body = append(body, '\n')

	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		idx := New(4096)
		if err := idx.Build(context.Background(), bytes.NewReader(body)); err != nil {
			b.Fatal(err)
		}
		if !idx.Done() {
			b.Fatal("index did not complete")
		}
	}
}
