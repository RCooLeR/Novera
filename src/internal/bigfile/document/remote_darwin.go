//go:build darwin

package document

import (
	"os"

	"golang.org/x/sys/unix"
)

func deferIndexForSource(file *os.File) bool {
	var info unix.Statfs_t
	return unix.Fstatfs(int(file.Fd()), &info) != nil || info.Flags&unix.MNT_LOCAL == 0
}
