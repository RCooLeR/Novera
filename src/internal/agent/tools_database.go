package agent

import (
	"context"
	"fmt"
	"strings"

	"novera/internal/db"
	"novera/internal/gitsvc"
)

type databaseApproval struct {
	db.ReviewedConnection
	RowLimit int `json:"rowLimit"`
}

func (s *Service) reviewDatabase(tool string, args map[string]any) (*databaseApproval, error) {
	var limit int
	switch tool {
	case "db_query":
		limit = 200
	case "db_list_tables":
		limit = 500
	default:
		return nil, nil
	}
	target, err := db.ReviewConnection(s.db, getStr(args, "connectionId"))
	if err != nil {
		return nil, err
	}
	return &databaseApproval{ReviewedConnection: target, RowLimit: limit}, nil
}

func (s *Service) registerDatabaseTools(m map[string]tool) {

	m["db_list_connections"] = tool{
		description: "List configured database connection IDs, names and kinds. Requires user approval.",
		gated:       true,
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
		description: "List tables and views for a database connection. Use the id from db_list_connections. Requires user approval.",
		gated:       true,
		parameters:  strSchema(map[string]any{"connectionId": prop("Connection id from db_list_connections")}, "connectionId"),
		runDatabase: func(ctx context.Context, _ map[string]any, approved databaseApproval) (string, error) {
			ts, err := approved.ListTables(ctx, s.db)
			if err != nil {
				return "", err
			}
			if len(ts) == 0 {
				return "(no tables)", nil
			}
			var b strings.Builder
			for i, t := range ts {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				if i >= approved.RowLimit {
					fmt.Fprintf(&b, "(+%d more tables not shown)\n", len(ts)-approved.RowLimit)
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
		runDatabase: func(ctx context.Context, args map[string]any, approved databaseApproval) (string, error) {
			r, err := approved.Query(ctx, s.db, getStr(args, "sql"), approved.RowLimit)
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
