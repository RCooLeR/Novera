package agent

import (
	"crypto/sha256"
	"fmt"
	"strconv"
)

// Correlate actions against the initiating workspace without writing its
// absolute path to the shared audit log.
func (s *Service) recordRunAction(action auditAction) {
	s.mu.Lock()
	lease := s.runs[action.RunID]
	if lease != nil && lease.workspace.root != "" {
		hash := sha256.Sum256([]byte(lease.workspace.root))
		action.WorkspaceID = fmt.Sprintf("%x", hash[:6])
	}
	s.mu.Unlock()
	if !s.audit.record(action) {
		s.emitActive(action.RunID, agentEvent{RunID: action.RunID, Type: "audit_warning", Text: "The local audit log could not record this action. Check file permissions and available disk space."})
	}
}

func (action auditAction) summary() string {
	var description string
	switch action.Tool {
	case "move_file", "copy_file":
		description = action.pathPair("from", "to")
	case "csv_to_sql", "extract_dump_table", "dump_table_to_csv", "clean_sql_dump", "csv_select_columns", "csv_add_column":
		description = action.pathPair("path", "outPath")
	case "split_dump":
		description = action.pathPair("path", "outDir")
	case "write_file", "apply_patch", "apply_edit", "append_file", "delete_file", "create_artifact",
		"read_file", "list_dir", "analyze_sql_dump", "infer_csv_schema", "git_diff":
		if path := getStr(action.Args, "path"); path != "" {
			description = auditPath(path)
		}
	case "run_command":
		description = action.describeFields("command")
	case "search_workspace":
		description = action.describeFields("query")
	case "http_request":
		description = action.describeFields("url")
	case "db_query", "db_list_tables":
		description = action.describeFields("connectionId", "sql")
	default:
		// Retain only omitted payload sizes for unrecognized tools.
		description = action.describeFields("command", "sql", "query")
	}
	if action.WorkspaceID == "" {
		return description
	}
	if description == "" {
		return "Folder " + action.WorkspaceID
	}
	return "Folder " + action.WorkspaceID + " · " + description
}

// Malformed calls may have arbitrary extra arguments. Do not persist an
// unrecognized field merely because it happens to resemble a file path.
func (action auditAction) describeFields(names ...string) string {
	fields := make(map[string]any, len(names))
	for _, name := range names {
		fields[name] = action.Args[name]
	}
	return auditSummary(fields)
}

func (action auditAction) pathPair(from, to string) string {
	return auditPath(getStr(action.Args, from)) + " → " + auditPath(getStr(action.Args, to))
}

func auditPath(path string) string {
	return clipAuditMetadata(strconv.QuoteToGraphic(path), 106)
}
