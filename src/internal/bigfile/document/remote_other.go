//go:build !darwin && !linux && !windows

package document

import "os"

func deferIndexForSource(_ *os.File) bool { return true }
