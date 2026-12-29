//go:build !windows && !linux

package fileio

import "os"

func (o *AtomicOutput) publishExclusive() error {
	if err := o.verifyOwnedTemp(); err != nil {
		return err
	}
	return os.Link(o.tempPath, o.finalPath)
}
