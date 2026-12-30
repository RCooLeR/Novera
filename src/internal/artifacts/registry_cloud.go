package artifacts

import "io/fs"

// Cloud Files tags share the base value and reserve bits 12..15 for their
// variants. Name-surrogate, app-execution and unknown tags remain disallowed.
func cloudRegistryTag(tag uint32) bool {
	return tag&^uint32(0x0000F000) == 0x9000001A
}

func cloudRegistryFileMode(mode fs.FileMode, tag uint32) bool {
	return cloudRegistryTag(tag) && (mode &^ fs.ModeIrregular).IsRegular()
}
