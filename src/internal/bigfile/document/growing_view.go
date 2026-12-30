package document

import (
	"crypto/sha256"
	"os"

	"novera/internal/bigfile/lineindex"
)

// Reuse the metadata sample without extra reads at open. Growth alone
// cannot distinguish appends from an overwrite that also extends the file.
const viewerPrefixBytes = 64 << 10

func viewerPrefixHash(sample []byte) [sha256.Size]byte {
	return sha256.Sum256(sample[:min(len(sample), viewerPrefixBytes)])
}

func (d *FileDocument) acceptReadState(info os.FileInfo) bool {
	if d.growingView {
		return info.Size() > d.size
	}
	return info.Size() == d.size && info.ModTime().Equal(d.mtime)
}

// WithGrowingView lends a cache-free reader for one display operation on a
// growing file. It sees only the original byte extent. The identity checks
// and prefix sample reject common rewrites but cannot prove append-only
// writes. Never use this for exact matches, editing, indexing or outputs.
// The callback must not close, retain or share the borrowed reader.
func (d *FileDocument) WithGrowingView(render func(*FileDocument) error) error {
	if err := d.beginRead(); err != nil {
		return err
	}
	defer d.endRead()
	view := &FileDocument{
		file: d.file, path: d.path, size: d.size, meta: d.meta, mtime: d.mtime,
		idx: lineindex.New(d.idx.EveryLines), growingView: true,
	}
	if err := view.validateHandleStateLocked(); err != nil {
		return err
	}
	prefix, err := readSample(d.file, d.size, viewerPrefixBytes)
	if err != nil {
		return err
	}
	if viewerPrefixHash(prefix) != d.viewPrefix {
		return ErrSourceChanged
	}
	if err := render(view); err != nil {
		return err
	}
	return view.validateHandleStateLocked()
}
