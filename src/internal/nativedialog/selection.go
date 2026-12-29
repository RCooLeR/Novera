// Package nativedialog normalizes native file and folder selections.
package nativedialog

import "strings"

// Selection returns an empty path on cancellation. Wails on Windows uses
// an internal error sentinel that callers outside its module cannot import.
func Selection(path string, err error) (string, error) {
	if err != nil {
		if strings.EqualFold(err.Error(), "cancelled by user") {
			return "", nil
		}
		return "", err
	}
	return path, nil
}
