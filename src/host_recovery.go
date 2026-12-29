package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"novera/internal/persistfile"
)

// A Windows session-end query is synchronous. Do not start a bridge round
// trip or a modal dialog on this window message.
const queryEndSession = 0x0011

func (s *Shell) queryEndSession(message uint32, hasStagedEdits func() bool) (uintptr, bool) {
	if message != queryEndSession {
		return 0, false
	}
	return 0, s.hasUnsavedResources() || hasStagedEdits()
}

func stagedReviewMessage(paths []string) string {
	var text strings.Builder
	text.WriteString("Novera still holds changes to these files. Choose No and reopen them to resume editing or save a copy.\n")
	for _, path := range paths {
		text.WriteString("\n")
		text.WriteString(strconv.QuoteToGraphic(path))
	}
	text.WriteString("\n\nQuit and discard these edits?")
	return text.String()
}

// Persist only fixed categories and timestamps. A framework error or panic
// can contain absolute paths, user text or provider details.
func hostFailureKind(err error) string {
	detail := strings.ToLower(err.Error())
	switch {
	case strings.Contains(detail, "webview2"):
		return "webview2"
	case strings.Contains(detail, "panic error"):
		return "panic"
	default:
		return "desktop"
	}
}

func reportHostFailure(kind string) {
	message := "Novera encountered a desktop error and needs to close. Reopen the app. If the problem continues, include the build version when reporting it."
	if kind == "webview2" {
		message = "Novera could not start Microsoft Edge WebView2. Install or repair the WebView2 Runtime, then reopen Novera.\n\nhttps://developer.microsoft.com/microsoft-edge/webview2/"
	}
	if dir, err := os.UserConfigDir(); err == nil {
		path := filepath.Join(dir, "Novera", "last-desktop-error.txt")
		record := fmt.Sprintf("%s %s\n", time.Now().UTC().Format(time.RFC3339), kind)
		if persistfile.WriteAtomic(path, []byte(record), 0o600) == nil {
			message += "\n\nThe time and error category were saved in " + path
		}
	}
	showHostFailure(message)
}
