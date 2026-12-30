package artifacts

import (
	"io/fs"
	"testing"
)

func TestRegistryCloudTagsKeepLinkAndFileTypeGuards(t *testing.T) {
	for variant := uint32(0); variant < 16; variant++ {
		tag := uint32(0x9000001A) | variant<<12
		if !cloudRegistryTag(tag) || !cloudRegistryFileMode(fs.ModeIrregular|0o600, tag) {
			t.Fatalf("cloud variant %#x was rejected", tag)
		}
		for _, mode := range []fs.FileMode{fs.ModeDir, fs.ModeSymlink, fs.ModeDevice, fs.ModeNamedPipe, fs.ModeSocket} {
			if cloudRegistryFileMode(mode|fs.ModeIrregular, tag) {
				t.Fatalf("cloud tag bypassed file type guard %#x", mode)
			}
		}
	}
	for _, tag := range []uint32{0, 0xA0000003, 0xA000000C, 0x8000001B, 0xB000001A, 0x90000027} {
		if cloudRegistryTag(tag) || cloudRegistryFileMode(fs.ModeIrregular|0o600, tag) {
			t.Fatalf("non-cloud/name-surrogate tag %#x was accepted", tag)
		}
	}
}
