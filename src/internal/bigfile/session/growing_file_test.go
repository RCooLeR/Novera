package session

import (
	"os"
	"testing"
	"testing/synctest"
	"time"
)

func TestGrowingFileWaitsForQuietBeforeReindexing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, id := openTestRegistryFile(t)
		defer r.Close(id)
		f, ok := r.Get(id)
		if !ok {
			t.Fatal("missing viewer")
		}
		path := f.Path
		synctest.Wait()
		if !f.Doc.IndexProgress().Done {
			t.Fatal("first open did not index immediately")
		}
		f.Release()

		for range 4 {
			out, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = out.WriteString("next\n")
			if closeErr := out.Close(); err != nil || closeErr != nil {
				t.Fatalf("append: %v, close: %v", err, closeErr)
			}
			f, err = r.ReopenIfClean(id)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(1200 * time.Millisecond)
			synctest.Wait()
			progress := f.Doc.IndexProgress()
			f.Release()
			if progress.Done || progress.Bytes != 0 {
				t.Fatalf("unnecessary scan during growth: %+v", progress)
			}
		}
		time.Sleep(growingFileIndexDelay)
		synctest.Wait()
		f, ok = r.Get(id)
		if !ok {
			t.Fatal("lost viewer")
		}
		defer f.Release()
		if p := f.Doc.IndexProgress(); !p.Done || p.Bytes != f.Doc.Size() {
			t.Fatalf("final generation was not indexed: %+v", p)
		}
	})
}
