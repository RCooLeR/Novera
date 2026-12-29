package bigfile

import (
	"context"
	"errors"
	"io"

	"novera/internal/bigfile/document"
	"novera/internal/bigfile/fileio"
)

type dataOutput struct {
	writer io.Writer
	size   int64
}

func (out *dataOutput) Write(p []byte) (int, error) {
	n, err := out.writer.Write(p)
	out.size += int64(n)
	return n, err
}

// Data tools always create a fresh file, even if the native save dialog
// offered to replace a file or a competing writer claimed the destination.
func writeDataOutput(ctx context.Context, doc *document.FileDocument, sourcePath, destination string, produce func(io.Writer) error, validate func(context.Context) error) (size int64, retErr error) {
	if doc == nil || produce == nil {
		return 0, errors.New("data output requires a source document and producer")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	out, err := fileio.OpenAtomicOutput(destination, []string{sourcePath}, 0o600)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, out.Cleanup()) }()
	counted := &dataOutput{writer: out}
	if err := produce(counted); err != nil {
		return counted.size, err
	}
	return counted.size, out.CommitContextValidated(ctx, func(ctx context.Context) error {
		if err := doc.ValidateUnchanged(); err != nil {
			return errors.Join(ErrOutputSourceChanged, err)
		}
		if validate != nil {
			return validate(ctx)
		}
		return ctx.Err()
	})
}
