package main

import "testing"

func TestNumericVersion(t *testing.T) {
	for _, tc := range []struct{ version, want string }{
		{"1.2.3", "1.2.3.0"},
		{"0.1.0-dev", "0.1.0.0"},
		{"1.2.3-rc.1+build-22", "1.2.3.0"},
		{"65535.0.0", "65535.0.0.0"},
		{"65536.0.0", ""},
		{"1.2", ""},
		{"v1.2.3", ""},
		{"01.2.3", ""},
		{"1.2.3-rc..1", ""},
	} {
		t.Run(tc.version, func(t *testing.T) {
			got, err := numericVersion(tc.version)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("numericVersion(%q) = %q, %v; expected %q", tc.version, got, err, tc.want)
			}
		})
	}
}

func TestManifestVersionTargetsTheApplication(t *testing.T) {
	const app = `<assemblyIdentity type="win32" name="com.rcooler.novera" version="0.1.0"/>`
	const dependency = `<assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0"/>`
	got := manifestVersion.ReplaceAllString(app+dependency, "${1}1.2.3.0${2}")
	want := `<assemblyIdentity type="win32" name="com.rcooler.novera" version="1.2.3.0"/>` + dependency
	if got != want {
		t.Fatalf("manifest version = %q; expected %q", got, want)
	}
}
