//go:build !windows

package document

import "os"

// Device and inode identity already support aliases on Unix.
func sourceAlias(_ *os.File) (string, bool) { return "", false }
