//go:build linux

package document

import (
	"os"

	"golang.org/x/sys/unix"
)

func deferIndexForSource(file *os.File) bool {
	var info unix.Statfs_t
	if err := unix.Fstatfs(int(file.Fd()), &info); err != nil {
		return true
	}
	// Include FUSE-backed cloud and SSH mounts. Local FUSE files can
	// still be explicitly indexed by the user.
	switch uint32(info.Type) {
	case 0x6969, 0xff534d42, 0xfe534d42, 0x517b, 0x65735546: // NFS, CIFS, SMB2, SMB, FUSE
		return true
	}
	return false
}
