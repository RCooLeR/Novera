//go:build !windows

package persistfile

import "os"

func CreateStage(dir, pattern string) (*os.File, error) { return os.CreateTemp(dir, pattern) }
func KeepStage(*os.File) error                          { return nil }
func Rename(from, to string) error                      { return os.Rename(from, to) }
