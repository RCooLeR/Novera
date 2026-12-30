//go:build !windows

package bigfile

import "os"

func publishServiceOutput(oldPath, newPath string, replace bool) error {
	if replace {
		return os.Rename(oldPath, newPath)
	}
	if err := os.Link(oldPath, newPath); err != nil {
		return err
	}
	_ = os.Remove(oldPath)
	return nil
}
