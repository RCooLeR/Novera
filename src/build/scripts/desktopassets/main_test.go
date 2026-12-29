package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopAssetsPreserveLogoAndPackageSizes(t *testing.T) {
	t.Chdir("../..")
	dir := t.TempDir()
	if err := stage(dir); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"appicon.png": 0, "appicon-128.png": 128} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		b := img.Bounds()
		if b.Dx() != b.Dy() || (size > 0 && b.Dx() != size) {
			t.Fatalf("%s: %v", name, b)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Fatalf("expected transparent padding in %s", name)
		}
	}
	for _, name := range []string{"Info.plist", "Info.dev.plist", "nfpm.yaml"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || strings.Contains(string(data), "CFBundleIconName") || strings.Contains(string(data), "./build/appicon.png") {
			t.Fatalf("%s: unexpected metadata, %v", name, err)
		}
	}
}
