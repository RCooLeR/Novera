package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readInstallerScript(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "windows", "nsis", "project.nsi"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func TestInstallerStagesExecutableBeforePublication(t *testing.T) {
	t.Parallel()
	script := readInstallerScript(t)
	_, publish, ok := strings.Cut(script, "Function PublishExecutable\n")
	if !ok {
		t.Fatal("missing executable publication function")
	}
	publish, _, _ = strings.Cut(publish, "FunctionEnd\n")
	for _, token := range []string{
		`GetTempFileName $StagedExecutable "$INSTDIR"`,
		`File "/oname=$StagedExecutable" "${ARG_WAILS_AMD64_BINARY}"`,
		`File "/oname=$StagedExecutable" "${ARG_WAILS_ARM64_BINARY}"`,
		`MoveFileExW(w "$StagedExecutable", w "$INSTDIR\${PRODUCT_EXECUTABLE}", i 0x9)`,
		`Delete "$StagedExecutable"`,
	} {
		if !strings.Contains(publish, token) {
			t.Errorf("missing staged publication step %q", token)
		}
	}
	stage := strings.Index(publish, "GetTempFileName")
	lastExtract := strings.LastIndex(publish, `File "/oname=$StagedExecutable"`)
	guard := strings.LastIndex(publish, "IfErrors executable_failed")
	replace := strings.Index(publish, "MoveFileExW")
	if stage < 0 || !(stage < lastExtract && lastExtract < guard && guard < replace) {
		t.Fatal("publication must come after all extraction branches and their error check")
	}
	if strings.Contains(script, "!insertmacro wails.files") {
		t.Fatal("direct extraction can overwrite an installed executable before setup succeeds")
	}
}

func TestInstallerUninstallPreservesProfileAndWorkspace(t *testing.T) {
	t.Parallel()
	script := readInstallerScript(t)
	_, uninstall, ok := strings.Cut(script, `Section "uninstall"`)
	if !ok {
		t.Fatal("missing uninstall section")
	}
	for _, line := range strings.Split(uninstall, "\n") {
		switch line = strings.TrimSpace(line); {
		case strings.EqualFold(line, `Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"`),
			strings.EqualFold(line, `Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"`),
			strings.EqualFold(line, `Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"`),
			strings.EqualFold(line, `RMDir "$INSTDIR"`):
		case strings.HasPrefix(strings.ToLower(line), "delete "), strings.HasPrefix(strings.ToLower(line), "rmdir "):
			t.Errorf("uninstall must only remove owned files and an empty install folder: %q", line)
		}
	}
	if !strings.Contains(uninstall, "profile and workspace data were kept") {
		t.Fatal("uninstall should disclose that profile and workspace data are retained")
	}
}
