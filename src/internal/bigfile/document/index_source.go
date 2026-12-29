package document

import (
	"context"
	"os"

	"novera/internal/bigfile/regularfile"
)

// Keep sequential reads off the viewport's synchronous file handle. Verify
// the new descriptor against the retained generation before scanning it.
func (d *FileDocument) openIndexSource(ctx context.Context) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	original, err := d.OpenedFileInfo()
	if err != nil {
		return nil, err
	}
	f, err := regularfile.Open(d.path)
	if err != nil {
		return nil, err
	}
	current, err := f.Stat()
	if err == nil && (!os.SameFile(original, current) || current.Size() != d.size || !current.ModTime().Equal(d.mtime)) {
		err = ErrSourceChanged
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return applyReadHint(f, d.path), nil
}
