package persistfile

import "os"

// CleanupStage captures the identity from the open handle. Closing may
// already remove the file on Windows. Never unlink a new occupant by name.
func CleanupStage(f *os.File) func() {
	info, err := f.Stat()
	return func() {
		_ = f.Close()
		if err != nil {
			return
		}
		if current, err := os.Lstat(f.Name()); err == nil && os.SameFile(info, current) {
			_ = os.Remove(f.Name())
		}
	}
}
