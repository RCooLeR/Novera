package agent

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"novera/internal/db"
)

func TestDatabaseToolsBindApprovalToProfileAndLimit(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"APPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(key, dir)
	}
	path := filepath.Join(dir, "example.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec("CREATE TABLE users (name TEXT); INSERT INTO users VALUES ('Ada'), ('Bob')"); err != nil {
		t.Fatal(err)
	}

	s := &Service{ws: trustedTestWorkspace(t), db: db.New(nil)}
	profile, err := s.db.SaveProfile(db.Profile{Name: "Example", Kind: "sqlite", File: path})
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := s.buildTools()
	for _, name := range []string{"db_list_connections", "db_query", "db_list_tables"} {
		if !tools[name].gated {
			t.Fatalf("%s would send database data without approval", name)
		}
	}
	for _, tc := range []struct {
		tool, output string
		limit        int
	}{
		{"db_query", "Ada", 200},
		{"db_list_tables", "users", 500},
	} {
		args := map[string]any{"connectionId": profile.ID}
		if tc.tool == "db_query" {
			args["sql"] = "SELECT name FROM users /* old /* v1 */ WHERE name = 'Ada'"
		}
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		intent, err := s.buildApprovalIntent("run", "call", tc.tool, string(raw), time.Now().Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if intent.database == nil || !strings.Contains(intent.canonical, fmt.Sprintf(`"rowLimit": %d`, tc.limit)) ||
			!strings.Contains(intent.canonical, profile.Name) || strings.Contains(intent.canonical, "secretRef") {
			t.Fatal("approval did not describe the effective database target and limit")
		}
		run := tools[tc.tool].runDatabase
		got, err := run(t.Context(), args, *intent.database)
		if err != nil || !strings.Contains(got, tc.output) || strings.Contains(got, "Bob") {
			t.Fatalf("%s = %q, %v", tc.tool, got, err)
		}
		profile.Name += " changed"
		if _, err := s.db.SaveProfile(profile); err != nil {
			t.Fatal(err)
		}
		if _, err := run(t.Context(), args, *intent.database); err == nil {
			t.Fatalf("%s followed a modified profile", tc.tool)
		}
	}
}
