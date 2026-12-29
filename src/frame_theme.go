package main

// Wails can deliver a single event argument directly or in a one-item list.
// Only accept a resolved palette. The renderer never supplies a window handle.
func frameTheme(data any) (dark, ok bool) {
	if args, wrapped := data.([]any); wrapped && len(args) == 1 {
		data = args[0]
	}
	switch data {
	case "dark":
		return true, true
	case "light":
		return false, true
	}
	return false, false
}
