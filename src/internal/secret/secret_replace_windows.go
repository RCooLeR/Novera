//go:build windows

package secret

import "novera/internal/persistfile"

// The shared replacement helper retries transient sharing errors and matches Unix
// rename(2) for an atomic same-directory publication over an existing store.
func replaceSecretFile(oldPath, newPath string) error {
	return persistfile.Rename(oldPath, newPath)
}
