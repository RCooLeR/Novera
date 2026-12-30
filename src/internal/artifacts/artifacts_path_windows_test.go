//go:build windows

package artifacts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegistryOpenedWindowsMetadataRetainsFileTypeGuards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if !registryOpenedRegular(file, info) {
		t.Fatal("ordinary opened registry file was rejected")
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	dirInfo, err := dir.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if registryOpenedRegular(dir, dirInfo) {
		t.Fatal("opened directory bypassed the regular-file guard")
	}
}
