package agent

import (
	"errors"
	"fmt"
	"strings"

	"novera/internal/workspace"
)

func (s *Service) registerChangesTools(m map[string]tool) {

	m["write_file"] = tool{
		description: "Create a new file, or fully replace an existing file's entire content (this overwrites the WHOLE file — to change part of an existing file prefer apply_edit or apply_patch). Requires user approval.",
		parameters: strSchema(map[string]any{
			"path":    prop("Workspace-relative file path"),
			"content": prop("Full new file content"),
		}, "path", "content"),
		mutating: true,
		runFile: func(args map[string]any, approved approvalIntentState) (string, error) {
			path := getStr(args, "path")
			rb, err := s.writeReviewedText(approved, "write_file", path, getStr(args, "content"))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("wrote %s (undo: %s)", path, rb.ID), nil
		},
	}

	m["apply_edit"] = tool{
		description: "Replace an exact, unique snippet in a file (surgical edit). read_file the path first so oldText matches the current text byte-for-byte; oldText must occur exactly once. Requires user approval.",
		parameters: strSchema(map[string]any{
			"path":    prop("Workspace-relative file path"),
			"oldText": prop("Exact existing text to replace (must be unique in the file)"),
			"newText": prop("Replacement text"),
		}, "path", "oldText", "newText"),
		mutating: true,
		runFile: func(args map[string]any, approved approvalIntentState) (string, error) {
			path := getStr(args, "path")
			oldText := getStr(args, "oldText")
			fc, err := s.readAgentFile(path)
			if err != nil {
				return "", err
			}
			if fc.Binary || fc.TooLarge {
				return "", errors.New("cannot edit a binary or oversized file")
			}
			oldText = matchLineEndings(fc.Content, oldText)
			n := strings.Count(fc.Content, oldText)
			if oldText == "" || n == 0 {
				return "", fmt.Errorf("oldText was not found in %s — read_file the path and copy an exact current snippet (including whitespace) before retrying", path)
			}
			if n > 1 {
				return "", fmt.Errorf("oldText is not unique (%d matches) — include more surrounding context", n)
			}
			updated := strings.Replace(fc.Content, oldText, matchLineEndings(fc.Content, getStr(args, "newText")), 1)
			rb, err := s.commitText(approved, "apply_edit", path, updated, fc)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("edited %s (undo: %s)", path, rb.ID), nil
		},
	}

	m["append_file"] = tool{
		description: "Append text to the end of a workspace file (creating it if missing). Requires user approval. Prefer apply_edit for changing existing content.",
		parameters: strSchema(map[string]any{
			"path":    prop("Workspace-relative file path"),
			"content": prop("Text to append at the end of the file"),
		}, "path", "content"),
		mutating: true,
		runFile: func(args map[string]any, approved approvalIntentState) (string, error) {
			path := getStr(args, "path")
			rb, err := s.writeReviewedText(approved, "append_file", path, getStr(args, "content"))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("appended to %s (undo: %s)", path, rb.ID), nil
		},
	}

	m["apply_patch"] = tool{
		description: "Apply a unified-diff patch (one or more hunks) to a single file. read_file the path first so the hunk context matches the current text. Provide 'path' and 'patch' (the unified diff body with @@ headers and space/-/+ lines). @@ line numbers may be approximate — each hunk is located by its context/removed lines, which must match the file exactly once. Use this for several edits to one file in a single call; requires user approval.",
		parameters: strSchema(map[string]any{
			"path":  prop("Workspace-relative file path to patch"),
			"patch": prop("Unified diff hunks (@@ ... @@ with ' ', '-', '+' lines)"),
		}, "path", "patch"),
		mutating: true,
		runFile: func(args map[string]any, approved approvalIntentState) (string, error) {
			path := getStr(args, "path")
			fc, err := s.readAgentFile(path)
			if err != nil {
				return "", err
			}
			if fc.Binary || fc.TooLarge {
				return "", errors.New("cannot patch a binary or oversized file")
			}
			hunks, err := parseUnifiedHunks(getStr(args, "patch"))
			if err != nil {
				return "", err
			}
			updated, err := applyHunks(fc.Content, hunks)
			if err != nil {
				return "", err
			}
			rb, err := s.commitText(approved, "apply_patch", path, updated, fc)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("patched %s with %d hunk(s) (undo: %s)", path, len(hunks), rb.ID), nil
		},
	}

	m["copy_file"] = tool{
		description: "Copy a workspace file from one path to another (overwrites the destination). Requires user approval.",
		parameters: strSchema(map[string]any{
			"from": prop("Source workspace-relative file path"),
			"to":   prop("Destination workspace-relative file path"),
		}, "from", "to"),
		mutating: true,
		runFile: func(args map[string]any, approved approvalIntentState) (string, error) {
			from, to := getStr(args, "from"), getStr(args, "to")
			data, existed, err := workspace.ReadRawBounded(s.ws, from, rollbackMaxFileBytes)
			if err != nil {
				return "", err
			}
			if !existed {
				return "", fmt.Errorf("source %q does not exist", from)
			}
			if err := checkRevision(approved.resources, from, fileRevision(data, true)); err != nil {
				return "", err
			}
			rb, err := s.rollback.snapshot(s.ws, "copy_file", "copy_file "+from+" -> "+to, to)
			if err != nil {
				return "", err
			}
			rb, err = s.rollback.commit(s.ws, approved, rb, data)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("copied %s -> %s (undo: %s)", from, to, rb.ID), nil
		},
	}

	m["move_file"] = tool{
		description: "Move or rename a workspace file. Requires user approval.",
		parameters: strSchema(map[string]any{
			"from": prop("Source workspace-relative file path"),
			"to":   prop("Destination workspace-relative file path"),
		}, "from", "to"),
		mutating: true,
		runFile: func(args map[string]any, approved approvalIntentState) (string, error) {
			from, to := getStr(args, "from"), getStr(args, "to")
			rb, err := s.rollback.snapshot(s.ws, "move_file", "move_file "+from+" -> "+to, from, to)
			if err != nil {
				return "", err
			}
			rb, err = s.rollback.commit(s.ws, approved, rb, nil)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("moved %s -> %s (undo: %s)", from, to, rb.ID), nil
		},
	}

	m["delete_file"] = tool{
		description: "Delete a regular workspace file up to 8 MiB. Requires user approval. The deletion can be undone with rollback_file_mutation.",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative path to delete")}, "path"),
		mutating:    true,
		runFile: func(args map[string]any, approved approvalIntentState) (string, error) {
			path := getStr(args, "path")
			rb, err := s.rollback.snapshot(s.ws, "delete_file", "delete_file "+path, path)
			if err != nil {
				return "", err
			}
			rb, err = s.rollback.commit(s.ws, approved, rb, nil)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("deleted %s (undo: %s)", path, rb.ID), nil
		},
	}

	m["list_rollbacks"] = tool{
		description: "List recent undoable file mutations (newest first) with their ids, so you can undo one with rollback_file_mutation.",
		parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		run: func(map[string]any) (string, error) {
			entries := s.rollback.list(s.ws)
			if len(entries) == 0 {
				return "(no undoable mutations recorded)", nil
			}
			var b strings.Builder
			for _, e := range entries {
				fmt.Fprintf(&b, "%s\t%s\t%s\n", e.ID, e.Tool, strings.Join(e.Files, ", "))
			}
			return strings.TrimRight(b.String(), "\n"), nil
		},
	}

	m["rollback_file_mutation"] = tool{
		description: "Undo a previous file mutation by its rollback id (from list_rollbacks or a write tool's result), restoring the affected files to their prior state. Requires user approval.",
		parameters:  strSchema(map[string]any{"id": prop("Rollback id, e.g. rb-3")}, "id"),
		mutating:    true,
		run: func(args map[string]any) (string, error) {
			e, err := s.rollback.rollback(s.ws, getStr(args, "id"))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("rolled back %s (%s): restored %s", e.ID, e.Tool, strings.Join(e.Files, ", ")), nil
		},
	}
}
