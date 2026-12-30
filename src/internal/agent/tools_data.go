package agent

import (
	"context"
	"fmt"
	"strings"

	"novera/internal/datatools"
)

func (s *Service) registerDataTools(m map[string]tool) {

	m["infer_csv_schema"] = tool{
		description: "Infer the column schema (SQL types, null counts, sample values) of a CSV/TSV file from a sample of its rows.",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative CSV/TSV path")}, "path"),
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			path := getStr(args, "path")
			if err := s.checkAgentPath(path); err != nil {
				return "", err
			}
			res, err := s.ws.InferTableSchema(ctx, path, "")
			if err != nil {
				return "", err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%d columns (sampled %d rows", len(res.Columns), res.RowsScanned)
			if res.Truncated {
				b.WriteString("+")
			}
			b.WriteString("):\n")
			for _, c := range res.Columns {
				fmt.Fprintf(&b, "- %s\t%s\t(nulls: %d", c.Name, c.Type, c.Null)
				if len(c.Samples) > 0 {
					fmt.Fprintf(&b, "; e.g. %s", strings.Join(c.Samples, ", "))
				}
				b.WriteString(")\n")
			}
			return b.String(), nil
		},
	}

	m["analyze_sql_dump"] = tool{
		description: "Inventory a SQL dump (.sql/.dump): its tables and CREATE/INSERT statement counts, without loading the whole file.",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative .sql/.dump path")}, "path"),
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			path := getStr(args, "path")
			if err := s.checkAgentPath(path); err != nil {
				return "", err
			}
			res, err := s.ws.AnalyzeSQLDump(ctx, path)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%d tables; %d CREATE, %d INSERT statements", len(res.Tables), res.CreateTables, res.InsertTables)
			if res.Mysqldump {
				b.WriteString("; mysqldump")
			}
			if res.Truncated {
				b.WriteString("; (scan capped)")
			}
			b.WriteByte('\n')
			const maxListed = 200
			for i, t := range res.Tables {
				if i >= maxListed {
					fmt.Fprintf(&b, "(+%d more tables)\n", len(res.Tables)-maxListed)
					break
				}
				fmt.Fprintf(&b, "- %s\n", t.Name)
			}
			return b.String(), nil
		},
	}

	m["csv_to_sql"] = tool{
		description: "Convert a CSV/TSV file to a .sql file (CREATE TABLE + batched INSERTs) at outPath. Requires user approval (writes a file).",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative CSV/TSV path"), "outPath": prop("Workspace-relative output .sql path"), "tableName": prop("SQL table name")}, "path", "outPath", "tableName"),
		mutating:    true,
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			sum, err := s.ws.ConvertCsvToSql(ctx, getStr(args, "path"), getStr(args, "outPath"), getStr(args, "tableName"), true)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("wrote %s (%d rows, %d bytes)", getStr(args, "outPath"), sum.Rows, sum.Bytes), nil
		},
	}

	m["extract_dump_table"] = tool{
		description: "Copy one table's statements out of a SQL dump (.sql/.dump) into a new file at outPath. Requires user approval.",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative dump path"), "table": prop("Table name (from analyze_sql_dump)"), "outPath": prop("Workspace-relative output .sql path")}, "path", "table", "outPath"),
		mutating:    true,
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			res, err := s.ws.ExtractDumpTable(ctx, getStr(args, "path"), getStr(args, "table"), getStr(args, "outPath"))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("extracted %q to %s (%d bytes)", getStr(args, "table"), getStr(args, "outPath"), res.Bytes), nil
		},
	}

	m["split_dump"] = tool{
		description: "Split a SQL dump into one .sql file per table under outDir. Requires user approval (writes files).",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative dump path"), "outDir": prop("Workspace-relative output directory")}, "path", "outDir"),
		mutating:    true,
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			outDir := directoryArgument(getStr(args, "outDir"))
			res, err := s.ws.SplitDump(ctx, getStr(args, "path"), outDir)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("wrote %d table files (%d bytes) under %s", res.Tables, res.Bytes, outDir), nil
		},
	}

	m["dump_table_to_csv"] = tool{
		description: "Extract a table's data from a PostgreSQL dump's COPY block into a CSV file. Requires user approval.",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative .sql/.dump path"), "table": prop("Table name (from analyze_sql_dump)"), "outPath": prop("Workspace-relative output .csv path")}, "path", "table", "outPath"),
		mutating:    true,
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			n, err := s.ws.DumpTableToCsv(ctx, getStr(args, "path"), getStr(args, "table"), getStr(args, "outPath"))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("wrote %s (%d rows)", getStr(args, "outPath"), n), nil
		},
	}

	m["clean_sql_dump"] = tool{
		description: "Clean a SQL dump into a new file: remove DEFINER clauses, rewrite ENGINE/CHARSET/COLLATE, drop AUTO_INCREMENT table options, and/or rename a database. Requires user approval.",
		parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":              prop("Workspace-relative .sql/.dump path"),
				"outPath":           prop("Workspace-relative output path"),
				"removeDefiner":     map[string]any{"type": "boolean", "description": "Strip DEFINER=user@host clauses"},
				"dropAutoIncrement": map[string]any{"type": "boolean", "description": "Strip table-option AUTO_INCREMENT=N"},
				"engine":            prop("Rewrite ENGINE= to this (e.g. InnoDB); empty leaves it"),
				"charset":           prop("Rewrite CHARSET/CHARACTER SET to this; empty leaves it"),
				"collation":         prop("Rewrite COLLATE to this; empty leaves it"),
				"fromDatabase":      prop("Database to rename. Only takes effect together with toDatabase — pass both or neither."),
				"toDatabase":        prop("New database name. Only takes effect together with fromDatabase — pass both or neither."),
			},
			"required": []string{"path", "outPath"},
		},
		mutating: true,
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			t := datatools.DumpTransform{
				RemoveDefiner:     getBool(args, "removeDefiner"),
				DropAutoIncrement: getBool(args, "dropAutoIncrement"),
				Engine:            getStr(args, "engine"),
				Charset:           getStr(args, "charset"),
				Collation:         getStr(args, "collation"),
				FromDatabase:      getStr(args, "fromDatabase"),
				ToDatabase:        getStr(args, "toDatabase"),
			}
			sum, err := s.ws.TransformDump(ctx, getStr(args, "path"), getStr(args, "outPath"), t)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("wrote %s (%d replacements, %d bytes)", getStr(args, "outPath"), sum.Replacements, sum.BytesOut), nil
		},
	}

	m["csv_select_columns"] = tool{
		description: "Write a new CSV/TSV keeping only the named columns, in the given order. Requires user approval.",
		parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    prop("Workspace-relative CSV/TSV path"),
				"outPath": prop("Workspace-relative output path"),
				"columns": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Column names to keep, in order"},
			},
			"required": []string{"path", "outPath", "columns"},
		},
		mutating: true,
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			n, err := s.ws.ProjectCsv(ctx, getStr(args, "path"), getStr(args, "outPath"), getStrSlice(args, "columns"))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("wrote %s (%d rows)", getStr(args, "outPath"), n), nil
		},
	}

	m["csv_add_column"] = tool{
		description: "Write a new CSV/TSV with a constant-valued column appended to every row. Requires user approval.",
		parameters:  strSchema(map[string]any{"path": prop("Workspace-relative CSV/TSV path"), "outPath": prop("Workspace-relative output path"), "name": prop("New column name"), "value": prop("Constant value for every row")}, "path", "outPath", "name", "value"),
		mutating:    true,
		runContext: func(ctx context.Context, args map[string]any) (string, error) {
			n, err := s.ws.AddCsvColumn(ctx, getStr(args, "path"), getStr(args, "outPath"), getStr(args, "name"), getStr(args, "value"))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("wrote %s (%d rows)", getStr(args, "outPath"), n), nil
		},
	}
}
