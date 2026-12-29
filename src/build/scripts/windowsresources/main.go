package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
)

var (
	versionPattern  = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	manifestVersion = regexp.MustCompile(`(<assemblyIdentity\b[^>]*\bname="com\.rcooler\.novera"[^>]*\bversion=")[^"]*(")`)
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: windowsresources version <version> | syso <version> <architecture>")
	}
	mode, version := args[0], args[1]
	numeric, err := numericVersion(version)
	if err != nil {
		return err
	}
	switch {
	case mode == "version" && len(args) == 2:
		fmt.Println(numeric)
		return nil
	case mode == "syso" && len(args) == 3:
		return generateSyso(version, numeric, args[2])
	default:
		return errors.New("usage: windowsresources version <version> | syso <version> <architecture>")
	}
}

func numericVersion(version string) (string, error) {
	parts := versionPattern.FindStringSubmatch(version)
	if parts == nil {
		return "", fmt.Errorf("invalid build version %q", version)
	}
	for _, part := range parts[1:] {
		if _, err := strconv.ParseUint(part, 10, 16); err != nil {
			return "", fmt.Errorf("Windows resource version component %q exceeds 65535", part)
		}
	}
	return parts[1] + "." + parts[2] + "." + parts[3] + ".0", nil
}

func generateSyso(version, numeric, arch string) error {
	if arch != "amd64" && arch != "arm64" {
		return fmt.Errorf("unsupported Windows architecture %q", arch)
	}
	const assets = "build/windows"
	var resource struct {
		Fixed map[string]string            `json:"fixed"`
		Info  map[string]map[string]string `json:"info"`
	}
	info, err := os.ReadFile(filepath.Join(assets, "info.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(info, &resource); err != nil {
		return err
	}
	if resource.Fixed == nil || len(resource.Info) == 0 {
		return errors.New("missing Windows version resource template")
	}
	resource.Fixed["file_version"] = numeric
	resource.Fixed["product_version"] = numeric
	for _, locale := range resource.Info {
		locale["FileVersion"] = numeric
		locale["ProductVersion"] = version
	}
	info, err = json.Marshal(resource)
	if err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(assets, "wails.exe.manifest"))
	if err != nil {
		return err
	}
	if len(manifestVersion.FindAllIndex(manifest, 2)) != 1 {
		return errors.New("missing or ambiguous Novera assembly version in Windows manifest")
	}
	manifest = manifestVersion.ReplaceAll(manifest, []byte("${1}"+numeric+"${2}"))

	temp, err := os.MkdirTemp("", "novera-windows-resources-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	infoPath, manifestPath := filepath.Join(temp, "info.json"), filepath.Join(temp, "app.manifest")
	if err := os.WriteFile(infoPath, info, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(manifestPath, manifest, 0o600); err != nil {
		return err
	}
	command := exec.Command("wails3", "generate", "syso", "-arch", arch,
		"-icon", filepath.Join("..", "bin", "desktop", "icon.ico"), "-manifest", manifestPath, "-info", infoPath,
		"-out", "wails_windows_"+arch+".syso")
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	return command.Run()
}
