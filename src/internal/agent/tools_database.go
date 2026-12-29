package agent

import (
	"context"
	"fmt"
	"strings"

	"novera/internal/gitsvc"
)

func (s *Service) registerDatabaseTools(m map[string]tool) {

	m["db_list_connections"] = tool{
		description: "List configured database connections (returns each connection's id, name, and kind).",
		parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		run: func(map[string]any) (string, error) {
			ps := s.db.ListProfiles()
			if len(ps) == 0 {
				return "(no database connections are configured)", nil
			}
			var b strings.Builder
			for _, p := range ps {
				fmt.Fprintf(&b, "%s  %s (%s)\n", p.ID, p.Name, p.Kind)
			}
			return b.String(), nil
		},
	}

	m["db_list_tables"] = tool{
		description: "List tables and views for a database connection. Use the id from db_list_connections.",
		parameters:  strSchema(map[string]any{"connectionId": prop("Connection id from db_list_connections")}, "connectionId"),
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			ts, err := s.db.ListTables(ctx, getStr(args, "connectionId"))
			if err != nil {
				return "", err
			}
			if len(ts) == 0 {
				return "(no tables)", nil
			}
			var b strings.Builder
			const maxListed = 500 // cap so a huge schema can't flood the model
			for i, t := range ts {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				if i >= maxListed {
					fmt.Fprintf(&b, "(+%d more tables not shown)\n", len(ts)-maxListed)
					break
				}
				fmt.Fprintf(&b, "%s\t%s\n", t.Type, t.Name)
			}
			return b.String(), nil
		},
	}

	m["db_query"] = tool{
		description: "Run a single read-only SELECT/WITH against a database connection (id from db_list_connections); other statements are rejected. Returns columns and rows. Requires user approval each call (it surfaces live database rows).",
		parameters:  strSchema(map[string]any{"connectionId": prop("Connection id"), "sql": prop("A single read-only SELECT/WITH query")}, "connectionId", "sql"),
		// Read-only, but it surfaces DB rows into the transcript (and onward via
		// the LLM channel), so a prompt-injection payload shouldn't be able to
		// exfiltrate data unattended. Gate each query behind explicit approval.
		gated: true,
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			r, err := s.db.Query(ctx, getStr(args, "connectionId"), getStr(args, "sql"), 200)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			b.WriteString(strings.Join(r.Columns, " | "))
			b.WriteByte('\n')
			for i, row := range r.Rows {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				for j, value := range row {
					if j > 0 {
						b.WriteString(" | ")
					}
					b.WriteString(value)
					if i < len(r.Clipped) && j < len(r.Clipped[i]) && r.Clipped[i][j] {
						b.WriteString(" [clipped]")
					}
				}
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "(%d rows", r.RowCount)
			if r.Truncated {
				b.WriteString(", truncated")
			}
			b.WriteString(")")
			return b.String(), nil
		},
	}

	m["git_diff"] = tool{
		description: "Show the staged and unstaged diff for one tracked file against HEAD. Use git_status to find paths. Sensitive files are excluded.",
		parameters:  strSchema(map[string]any{"path": prop("Literal workspace-relative file path")}, "path"),
		run: func(args map[string]any) (string, error) {
			path := getStr(args, "path")
			if err := s.checkAgentPath(path); err != nil {
				return "", err
			}
			out, err := gitsvc.FileDiff(s.git, path)
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(out) == "" {
				return "(no changes vs HEAD)", nil
			}
			return out, nil
		},
	}
}
