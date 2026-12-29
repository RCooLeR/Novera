//go:build !windows && !linux && !darwin

package workspace

import "errors"

func renameNoReplace(oldPath, newPath string) error {
	// A check followed by os.Rename would overwrite a racing destination.
	return errors.ErrUnsupported
}
