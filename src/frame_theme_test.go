package main

import "testing"

func TestFrameThemeAcceptsOnlyResolvedPalettes(t *testing.T) {
	for _, tc := range []struct {
		data     any
		dark, ok bool
	}{
		{"dark", true, true},
		{[]any{"light"}, false, true},
		{"system", false, false},
		{[]any{"dark", "light"}, false, false},
		{map[string]any{"dark": true}, false, false},
		{nil, false, false},
	} {
		if dark, ok := frameTheme(tc.data); dark != tc.dark || ok != tc.ok {
			t.Errorf("frameTheme(%v) = %t, %t", tc.data, dark, ok)
		}
	}
}
