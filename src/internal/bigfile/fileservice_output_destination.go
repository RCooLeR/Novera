package bigfile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"novera/internal/bigfile/fileio"
)

var ErrOutputDestinationChanged = errors.New("output destination changed since approval; choose it again")

type outputDestination struct {
	path      string
	info      fs.FileInfo // nil means approval observed an absent destination
	checkOpen func() error
}

func captureOutputDestination(path string) (*outputDestination, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return &outputDestination{path: abs}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("output destination must be a regular file without a link")
	}
	if info.Mode().Perm()&0o222 == 0 {
		return nil, errors.New("output destination is read-only; choose a writable file")
	}
	return &outputDestination{path: abs, info: info}, nil
}

func (s *FileService) reviewOutputDestination(path string) (*outputDestination, error) {
	expected, err := captureOutputDestination(path)
	if err != nil {
		return nil, err
	}
	expected.checkOpen = func() error {
		if expected.info != nil && s.reg.HasOpenIdentity(expected.info) {
			return errors.New("output destination is open in Novera; close its tab before saving over it")
		}
		for _, opened := range s.reg.Paths() {
			if same, err := fileio.SamePath(opened, expected.path); err != nil {
				return err
			} else if same {
				return errors.New("output destination is open in Novera; close its tab before saving over it")
			}
		}
		return nil
	}
	if err := expected.validate(); err != nil {
		return nil, err
	}
	return expected, nil
}

func (d *outputDestination) validate() error {
	current, err := os.Lstat(d.path)
	if d.info == nil {
		if !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return ErrOutputDestinationChanged
		}
	} else {
		if err != nil || !current.Mode().IsRegular() || !os.SameFile(d.info, current) || d.info.Size() != current.Size() || !d.info.ModTime().Equal(current.ModTime()) || d.info.Mode() != current.Mode() {
			return ErrOutputDestinationChanged
		}
	}
	if d.checkOpen != nil {
		return d.checkOpen()
	}
	return nil
}

type outputDestinationContextKey struct{}

func withOutputDestination(ctx context.Context, expected *outputDestination) context.Context {
	return context.WithValue(ctx, outputDestinationContextKey{}, expected)
}

func destinationFromContext(ctx context.Context, path string) (*outputDestination, error) {
	if expected, ok := ctx.Value(outputDestinationContextKey{}).(*outputDestination); ok && expected != nil {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if expected.path != abs {
			return nil, fmt.Errorf("approved output path differs from publication path")
		}
		if err := expected.validate(); err != nil {
			return nil, err
		}
		return expected, nil
	}
	return captureOutputDestination(path)
}
