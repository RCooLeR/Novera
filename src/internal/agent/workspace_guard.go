package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"novera/internal/paths"
	"novera/internal/workspace"
)

type agentWorkspace struct {
	root       string
	generation uint64
}

func trustedAgentWorkspace(ws *workspace.Service) (agentWorkspace, error) {
	root, generation, err := workspace.TrustedWorkspaceIdentity(ws)
	return agentWorkspace{root: root, generation: generation}, err
}

var errProtectedPath = errors.New("Agent file tools cannot access sensitive files, repository metadata, or linked paths")

// Check every component, including the workspace itself if a metadata
// directory was opened directly. This is a name policy, not content scanning.
func protectedName(path string) bool {
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		name := strings.ToLower(strings.TrimRight(part, ". "))
		switch name {
		case ".git", ".hg", ".svn", ".ssh", ".aws", ".gnupg", ".kube", ".docker",
			".netrc", "_netrc", ".npmrc", ".pypirc", ".git-credentials", ".htpasswd",
			"kubeconfig", "wp-config.php", "secret",
			"credentials", "secrets", "id_rsa", "id_dsa", "id_ed25519", "id_ecdsa":
			return true
		}
		switch filepath.Ext(name) {
		case ".env", ".pem", ".key", ".p8", ".p12", ".pfx", ".ppk", ".jks", ".kdbx",
			".keystore", ".tfstate", ".tfvars":
			return true
		}
		if strings.HasPrefix(name, ".env") || strings.HasPrefix(name, "credentials.") ||
			strings.HasPrefix(name, "secret.") || strings.HasPrefix(name, "secrets.") ||
			strings.HasPrefix(name, "service-account.") || strings.HasPrefix(name, "service-account-") ||
			strings.Contains(name, ".tfstate.") || strings.HasSuffix(name, ".tfvars.json") {
			return true
		}
		// DOS short names can hide the long spelling of a protected entry.
		if i := strings.LastIndexByte(name, '~'); i >= 0 && i+1 < len(name) && name[i+1] >= '0' && name[i+1] <= '9' {
			return true
		}
	}
	return false
}

func checkAgentPath(root, rel string) error {
	if protectedName(root) || protectedName(rel) || strings.ContainsRune(rel, ':') {
		return errProtectedPath
	}
	// ResolveEntry refuses linked parents even when the final file has not
	// been created yet. Never follow a link at the leaf, either.
	path, err := paths.ResolveEntry(root, rel)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return nil
	}
	if !info.Mode().IsRegular() || !singleFileLink(path, info) {
		return errProtectedPath
	}
	return nil
}

func (s *Service) checkAgentPath(rel string) error {
	root, err := workspace.TrustedRoot(s.ws)
	if err != nil {
		return err
	}
	return checkAgentPath(root, rel)
}

func (s *Service) readAgentFile(rel string) (workspace.FileContent, error) {
	if err := s.checkAgentPath(rel); err != nil {
		return workspace.FileContent{}, err
	}
	return s.ws.ReadFile(rel)
}

func (s *Service) allowScan(root, rel string) bool {
	current, err := workspace.TrustedRoot(s.ws)
	return err == nil && root == current && checkAgentPath(root, rel) == nil
}
