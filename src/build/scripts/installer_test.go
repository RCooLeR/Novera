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

func TestInstallerShipsDependencyNoticesBesideExecutable(t *testing.T) {
	t.Parallel()
	script := readInstallerScript(t)
	setup, uninstall, ok := strings.Cut(script, `Section "uninstall"`)
	if !ok {
		t.Fatal("missing uninstall section")
	}
	_, install, ok := strings.Cut(setup, "Call PublishExecutable\n")
	if !ok {
		t.Fatal("missing executable publication")
	}
	install, _, _ = strings.Cut(install, "SectionEnd")
	if !strings.HasPrefix(strings.TrimSpace(install), `SetOutPath "$INSTDIR"`) {
		t.Fatal("dependency files must be installed beside the executable")
	}
	for _, name := range []string{"THIRD-PARTY-NOTICES.txt", "THIRD-PARTY-INVENTORY.json"} {
		if !strings.Contains(install, `File "/oname=`+name+`" "${NOVERA_NOTICES_DIR}\`+name+`"`) {
			t.Errorf("missing dependency file %q", name)
		}
		if !strings.Contains(uninstall, `Delete "$INSTDIR\`+name+`"`) {
			t.Errorf("uninstaller must remove its dependency file %q", name)
		}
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
			strings.EqualFold(line, `Delete "$INSTDIR\THIRD-PARTY-NOTICES.txt"`),
			strings.EqualFold(line, `Delete "$INSTDIR\THIRD-PARTY-INVENTORY.json"`),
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

func TestWindowsReleaseRequiresSignedInstallers(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := strings.ReplaceAll(string(data), "\r\n", "\n")
	_, packaging, ok := strings.Cut(workflow, "\n  package:\n")
	if !ok {
		t.Fatal("missing release packaging job")
	}
	packaging, release, ok := strings.Cut(packaging, "\n  goreleaser:\n")
	if !ok {
		t.Fatal("missing release asset checks")
	}
	for _, step := range []string{
		"needs: [release-gate, validate, security]",
		`task windows:sign:installer "ARCH=$arch"`,
		`Get-AuthenticodeSignature -LiteralPath $file`,
		`$signature.SignerCertificate.Thumbprint -ne $env:SIGN_THUMBPRINT`,
		`$signature.TimeStamperCertificate`,
		`Copy-Item "bin/Novera-$arch-installer.exe" "dist/release/Novera_${env:GITHUB_REF_NAME}_${target}_installer.exe"`,
	} {
		_, rest, found := strings.Cut(packaging, step)
		if !found {
			t.Fatalf("missing or out-of-order Windows release check %q", step)
		}
		packaging = rest
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if !strings.Contains(release, "windows_"+arch+"_installer.exe") {
			t.Errorf("release checksums must require the %s installer", arch)
		}
	}
}
