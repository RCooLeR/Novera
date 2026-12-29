//go:build !windows

package agent

import (
	"os"
	"syscall"
)

func singleFileLink(_ string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
