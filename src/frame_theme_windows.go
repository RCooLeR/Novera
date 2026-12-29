package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Wails sets the native caption at creation. Keep it in sync with the
// webview when the user changes the palette during the session.
func setNativeFrameTheme(handle uintptr, dark bool) {
	var enabled int32
	if dark {
		enabled = 1
	}
	// Older Windows versions can keep the system caption.
	_ = windows.DwmSetWindowAttribute(windows.HWND(handle), windows.DWMWA_USE_IMMERSIVE_DARK_MODE, unsafe.Pointer(&enabled), uint32(unsafe.Sizeof(enabled)))
}
