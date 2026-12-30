package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"novera/internal/settings"
	"novera/internal/workspace"
)

func (s *Service) registerInspectTools(m map[string]tool) {

	m["list_files"] = tool{
		description: "List source file paths in the workspace — a project overview / way to find candidate files. Generated noise (lockfiles, minified bundles, source maps, *.pb.go/_pb2.py, *.generated.*) is omitted to keep it focused, so never conclude a file is absent from this listing alone; reach hidden files with list_dir or read_file by exact path.",
		parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		runContext: func(ctx context.Context, _ map[string]any) (string, error) {
			files, err := s.ws.ListAllFiles(ctx)
			if err != nil {
				return "", err
			}
			// Drop generated noise from the bulk listing so it doesn't waste
			// the model's token budget (the UI quick-open still shows them).
			kept := files[:0]
			for _, f := range files {
				if !isAgentNoiseFile(f) && !protectedName(f) {
					kept = append(kept, f)
				}
			}
			if len(kept) == 0 {
				return "(no source files)", nil
			}
			return strings.Join(kept, "\n"), nil
		},
	}

	m["read_file"] = tool{
		description: "Read a bounded page of a workspace text file. To continue, pass the next byte offset returned in the previous page.",
		parameters: strSchema(map[string]any{
			"path":   prop("Workspace-relative file path"),
			"offset": map[string]any{"type": "integer", "minimum": 0, "description": "Source byte offset, default 0"},
		}, "path"),
		run: func(args map[string]any) (string, error) {
			offset, _ := args["offset"].(float64)
			if offset < 0 || offset > 1<<53-1 || float64(int64(offset)) != offset {
				return "", errors.New("invalid byte offset")
			}
			return s.readToolPage(getStr(args, "path"), int64(offset), s.toolOutputLimit())
		},
	}

	m["search_workspace"] = tool{
		description: "Search file contents for a literal substring (case-insensitive, not a regex). Returns matching path:line: text. Large files, binary files, and build/vendor dirs are skipped and results are capped, so \"(no matches)\" means none in the scanned set, not proof of absence.",
		parameters:  strSchema(map[string]any{"query": prop("Text to search for")}, "query"),
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			r, err := workspace.SearchFiltered(ctx, s.ws, getStr(args, "query"), false, s.allowScan)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			for _, m := range r.Matches {
				fmt.Fprintf(&b, "%s:%d: %s\n", m.Path, m.Line, strings.TrimSpace(m.Text))
			}
			if b.Len() == 0 {
				return "(no matches in the scanned set)", nil
			}
			if r.Truncated {
				b.WriteString("(results capped — narrow your query to see the rest)\n")
			}
			return b.String(), nil
		},
	}

	m["list_dir"] = tool{
		description: "List the immediate (non-recursive) entries of one directory, including generated files that list_files hides. Use \"\" or \".\" for the workspace root (path is optional).",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative directory path, empty for root")}),
		run: func(args map[string]any) (string, error) {
			rel := directoryArgument(getStr(args, "path"))
			if rel != "" && rel != "." {
				if err := s.checkAgentPath(rel); err != nil {
					return "", err
				}
			}
			entries, err := s.ws.ListDir(rel)
			if err != nil {
				return "", err
			}
			if len(entries) == 0 {
				return "(empty)", nil
			}
			var b strings.Builder
			for _, e := range entries {
				if protectedName(e.Path) {
					continue
				}
				kind := "file"
				if e.IsDir {
					kind = "dir "
				}
				fmt.Fprintf(&b, "%s  %s\n", kind, e.Path)
			}
			return b.String(), nil
		},
	}

	m["read_many_files"] = tool{
		description: "Read several text files at once — prefer this over repeated read_file calls when you already know 2+ paths. Provide 'paths' as an array of workspace-relative paths; combined output is capped.",
		parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Workspace-relative file paths"},
			},
			"required": []string{"paths"},
		},
		run: func(args map[string]any) (string, error) {
			raw, _ := args["paths"].([]any)
			if len(raw) == 0 {
				return "", errors.New("paths is required")
			}
			limit := s.toolOutputLimit()
			var b strings.Builder
			for _, p := range raw {
				path, ok := p.(string)
				if !ok || strings.TrimSpace(path) == "" {
					continue
				}
				fmt.Fprintf(&b, "===== %s =====\n", path)
				if b.Len()+128 >= limit {
					break
				}
				text, err := s.readToolPage(path, 0, limit-b.Len())
				if err != nil {
					fmt.Fprintf(&b, "(error: %s)\n\n", err.Error())
				} else {
					b.WriteString(text)
					b.WriteString("\n\n")
				}
				if b.Len() > limit {
					break
				}
			}
			return clip(b.String(), limit), nil
		},
	}

	m["git_status"] = tool{
		description: "Show the current git branch and changed files.",
		parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		run: func(map[string]any) (string, error) {
			st, err := s.git.Status()
			if err != nil {
				return "", err
			}
			if !st.Available {
				return st.Message, nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "branch: %s\n", st.Branch)
			for _, c := range st.Staged {
				fmt.Fprintf(&b, "staged   %s %s\n", c.Summary, c.Path)
			}
			for _, c := range st.Unstaged {
				fmt.Fprintf(&b, "unstaged %s %s\n", c.Summary, c.Path)
			}
			return b.String(), nil
		},
	}

	m["read_diagnostics"] = tool{
		description: "Scan the workspace for code markers (TODO/FIXME/HACK/XXX) and unresolved merge-conflict markers, with file:line. This does NOT run a compiler, type-checker, or linter — to find build/type/lint errors, run the project's build or lint via run_command.",
		parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		runContext: func(ctx context.Context, _ map[string]any) (string, error) {
			d, err := workspace.DiagnosticsFiltered(ctx, s.ws, s.allowScan)
			if err != nil {
				return "", err
			}
			if len(d.Items) == 0 {
				return "(no issues in the scanned set)", nil
			}
			var b strings.Builder
			for _, it := range d.Items {
				fmt.Fprintf(&b, "%s:%d [%s] %s\n", it.Path, it.Line, it.Kind, it.Message)
			}
			return b.String(), nil
		},
	}
}

// agentNoiseNames / agentNoiseSuffixes classify generated files that are pure
// token-waste in the agent's bulk file listing. This trims ONLY list_files —
// the workspace search/diagnostics and read_file by explicit path still reach
// these files (lockfiles are legitimate quick-open targets, just not useful in
// a flat dump to the model).
var agentNoiseNames = map[string]bool{
	"package-lock.json": true, "yarn.lock": true, "pnpm-lock.yaml": true,
	"bun.lockb": true, "go.sum": true, "cargo.lock": true, "poetry.lock": true,
	"pipfile.lock": true, "composer.lock": true, "gemfile.lock": true, "pubspec.lock": true,
}

var agentNoiseSuffixes = []string{".min.js", ".min.css", ".map", ".bundle.js", ".lock", ".snap", ".pb.go", "_pb2.py"}

func isAgentNoiseFile(rel string) bool {
	base := rel
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		base = rel[i+1:] // ListAllFiles returns slash-separated paths
	}
	base = strings.ToLower(base)
	if agentNoiseNames[base] {
		return true
	}
	if strings.Contains(base, ".generated.") {
		return true
	}
	for _, suf := range agentNoiseSuffixes {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	return false
}

func (s *Service) toolOutputLimit() int {
	if s.settings == nil {
		return settings.DefaultAgentMaxToolOutputChars
	}
	return s.settings.Load().Agent.Normalized().MaxToolOutputChars
}

// Keep the continuation outside the content budget. The range reader aligns
// multibyte boundaries and reports progress in the original byte encoding.
func (s *Service) readToolPage(path string, offset int64, limit int) (string, error) {
	if err := s.checkAgentPath(path); err != nil {
		return "", err
	}
	page, err := s.ws.ReadFileRange(path, offset, max(1, limit-96))
	if err != nil {
		return "", err
	}
	if page.Binary {
		return "(binary file)", nil
	}
	if page.EOF {
		return page.Text, nil
	}
	next := page.Offset + int64(page.Length)
	if next <= offset {
		return "", errors.New("text reader did not advance")
	}
	return fmt.Sprintf("[next byte offset: %d, total bytes: %d]\n%s", next, page.Total, page.Text), nil
}
