package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"novera/internal/settings"
	"novera/internal/workspace"
)

func trustTestWorkspace(t *testing.T, ws *workspace.Service) {
	t.Helper()
	root, generation := workspace.ApprovalWorkspaceIdentity(ws)
	if err := workspace.TrustWorkspace(ws, root, generation); err != nil {
		t.Fatal(err)
	}
}

func trustedTestWorkspace(t *testing.T) *workspace.Service {
	t.Helper()
	ws, _ := openApprovalWorkspace(t)
	return ws
}

func testAgentWorkspace(t *testing.T, ws *workspace.Service) agentWorkspace {
	t.Helper()
	folder, err := trustedAgentWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestAgentRequiresTrustAndCancelsOnReopen(t *testing.T) {
	ws := workspace.New()
	root := t.TempDir()
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	s := &Service{ws: ws}
	if _, err := s.Start("inspect project"); !errors.Is(err, workspace.ErrUntrusted) {
		t.Fatalf("untrusted Start: %v", err)
	}
	if _, err := s.runCommand(t.Context(), "echo test", time.Second); !errors.Is(err, workspace.ErrUntrusted) {
		t.Fatalf("untrusted command: %v", err)
	}
	trustTestWorkspace(t, ws)
	folder := testAgentWorkspace(t, ws)
	s.runs = map[string]*runLease{"old": {workspace: folder}}
	if _, err := ws.Open(root); err != nil {
		t.Fatal(err)
	}
	trustTestWorkspace(t, ws)
	result := s.dispatch(t.Context(), "old", wireToolCall{Function: wireFunc{Name: "read_file"}}, nil, nil, settings.Agent{})
	if !result.canceled {
		t.Fatal("old run survived reopening and trusting the same path")
	}
	if _, err := s.runCommandAt(t.Context(), folder.root, folder.generation, "echo test", time.Second); !errors.Is(err, workspace.ErrWorkspaceChanged) {
		t.Fatalf("stale command: %v", err)
	}
}

func TestAgentOmitsSensitiveContentsFromReadsAndScans(t *testing.T) {
	s := newLifecycleService(t, nil)
	root := s.ws.Root()
	inspect := func(name string, args map[string]any) (string, error) {
		t.Helper()
		tool := s.toolset[name]
		if tool.runContext != nil {
			return tool.runContext(t.Context(), args)
		}
		if tool.run == nil {
			t.Fatalf("%s has no inspection handler", name)
		}
		return tool.run(args)
	}
	const private = "TODO: withheld-marker"
	const public = "TODO: visible-marker"
	if err := os.Mkdir(filepath.Join(root, ".docker"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		".env", ".ENV.local", ".env~", ".env-prod", "credentials.csv", "id_rsa", "private.pem", "secrets.sql",
		"terraform.tfstate", "terraform.tfstate.backup", "prod.tfvars", "prod.tfvars.json", ".docker/config.json",
		"kubeconfig", "release.keystore", "key.p8", ".htpasswd", "secret.yaml", "wp-config.php", "service-account-prod.json",
		"public.txt",
	} {
		payload := private
		if rel == "public.txt" {
			payload = public
		}
		if err := os.WriteFile(filepath.Join(root, rel), []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		if rel != "public.txt" {
			if _, err := inspect("read_file", map[string]any{"path": rel}); !errors.Is(err, errProtectedPath) {
				t.Errorf("read_file(%q): %v", rel, err)
			}
		}
	}
	for tool, path := range map[string]string{
		"infer_csv_schema": "credentials.csv", "analyze_sql_dump": "secrets.sql", "git_diff": ".env",
	} {
		if _, err := inspect(tool, map[string]any{"path": path}); !errors.Is(err, errProtectedPath) {
			t.Errorf("%s: %v", tool, err)
		}
	}
	for tool, args := range map[string]map[string]any{
		"search_workspace": {"query": "marker"},
		"read_diagnostics": {},
		"read_many_files":  {"paths": []any{".env", "public.txt"}},
	} {
		got, err := inspect(tool, args)
		if err != nil || strings.Contains(got, "withheld-marker") || !strings.Contains(got, "visible-marker") {
			t.Errorf("%s exposed protected data or lost public results: %q, %v", tool, got, err)
		}
	}
}

func TestAgentProtectsMetadataAndAliasesBeforeApproval(t *testing.T) {
	ws, root := openApprovalWorkspace(t)
	s := &Service{ws: ws}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".git", "config")
	if err := os.WriteFile(config, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	for tool, args := range map[string]string{
		"append_file": `{"path":".git/config"}`,
		"move_file":   `{"from":"file","to":"sub/.GIT/hooks/new"}`,
		"copy_file":   `{"from":"file","to":"GIT~1/config"}`,
		"split_dump":  `{"path":"data.sql","outDir":".git/hooks"}`,
	} {
		if _, err := s.buildApprovalIntent("run", "call", tool, args, time.Now().Add(time.Minute)); !errors.Is(err, errProtectedPath) {
			t.Errorf("%s metadata check: %v", tool, err)
		}
	}
	t.Run("hard link", func(t *testing.T) {
		if err := os.Link(config, filepath.Join(root, "linked.txt")); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if _, err := s.readAgentFile("linked.txt"); !errors.Is(err, errProtectedPath) {
			t.Fatalf("read of linked metadata: %v", err)
		}
	})
	t.Run("linked parent", func(t *testing.T) {
		if err := os.Symlink(".git", filepath.Join(root, "alias")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := s.buildApprovalIntent("run", "call", "write_file", `{"path":"alias/new"}`, time.Now().Add(time.Minute)); err == nil {
			t.Fatal("accepted metadata write through a linked directory")
		}
	})
}

func TestReadToolPagesFollowDecodedBoundaries(t *testing.T) {
	s := newLifecycleService(t, nil)
	content := strings.Repeat("🙂abc", 120)
	if err := os.WriteFile(filepath.Join(s.ws.Root(), "sample.txt"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for offset := int64(0); offset < int64(len(content)); {
		page, err := s.readToolPage("sample.txt", offset, 143)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(page, "[next byte offset: ") {
			got.WriteString(page)
			break
		}
		_, page, ok := strings.Cut(page, "\n")
		if !ok || len(page) == 0 {
			t.Fatalf("no progress at %d", offset)
		}
		offset += int64(len(page))
		got.WriteString(page)
	}
	if got.String() != content {
		t.Fatal("page boundary changed text")
	}
}
