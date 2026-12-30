//go:build !windows

package artifacts

import (
	"os"
	"path/filepath"
)

func canonicalRegistryRoot(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

func registryPathLinkStatus(path string) (resolved string, linked bool, err error) {
	resolved, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", false, err
	}
	return resolved, !sameRegistryPath(path, resolved), nil
}

func registryRegularMode(mode os.FileMode) bool {
	return mode.IsRegular()
}

func registryOpenedRegular(_ *os.File, info os.FileInfo) bool {
	return info.Mode().IsRegular()
}
