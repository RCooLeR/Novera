package workspace

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"novera/internal/datatools"
	"novera/internal/paths"
)

// InferTableSchema infers a SQL-ish column schema for a CSV/TSV file from a
// bounded sample (column types, null counts, examples). A "Tools" utility and an
// agent tool both call this. delimiter "" auto-detects.
func (s *Service) InferTableSchema(parent context.Context, rel, delimiter string) (datatools.SchemaResult, error) {
	w := s.beginTransform()
	abs, err := paths.Resolve(w.root, rel)
	if err != nil {
		return datatools.SchemaResult{}, err
	}
	ext := strings.ToLower(filepath.Ext(rel))
	if ext != ".csv" && ext != ".tsv" {
		return datatools.SchemaResult{}, fmt.Errorf("schema inference supports CSV/TSV files, not %s", ext)
	}
	f, err := os.Open(abs)
	if err != nil {
		return datatools.SchemaResult{}, err
	}
	defer f.Close()
	sniff := make([]byte, 64<<10)
	n, _ := io.ReadFull(f, sniff)
	comma, _ := resolveDelimiter(delimiter, ext, sniff[:n])
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return datatools.SchemaResult{}, err
	}
	result, err := datatools.InferCSVSchema(contextReader{ctx: parent, r: f}, comma, 200)
	if err == nil {
		err = w.validate()
	}
	return result, err
}

// AnalyzeSQLDump inventories the tables and statements in a .sql/.dump file
// (streamed; safe on multi-GB dumps). Backs a "Tools" utility and an agent tool.
func (s *Service) AnalyzeSQLDump(parent context.Context, rel string) (datatools.DumpSummary, error) {
	w := s.beginTransform()
	var sum datatools.DumpSummary
	err := w.runTracked(parent, "dump-analyze", "Analyze "+rel, func(ctx context.Context) error {
		abs, err := paths.Resolve(w.root, rel)
		if err != nil {
			return err
		}
		f, err := os.Open(abs)
		if err != nil {
			return err
		}
		defer f.Close()
		sum, err = datatools.AnalyzeSQLDumpContext(ctx, f, 0)
		if err == nil {
			err = w.validate()
		}
		return err
	})
	return sum, err
}

// DumpExtractResult reports the outputs of a dump extract/split.
type DumpExtractResult struct {
	Outputs []string `json:"outputs"` // workspace-relative output paths
	Tables  int      `json:"tables"`
	Bytes   int64    `json:"bytes"`
}

// prepCsvConvert uses the sample for names only. Later values may contain
// leading zeroes, long identifiers or a different type entirely.
func (w transformWorkspace) prepCsvConvert(rel string) (abs string, comma rune, names, types []string, err error) {
	abs, err = paths.Resolve(w.root, rel)
	if err != nil {
		return
	}
	ext := strings.ToLower(filepath.Ext(rel))
	if ext != ".csv" && ext != ".tsv" {
		err = fmt.Errorf("CSV→SQL supports CSV/TSV files, not %s", ext)
		return
	}
	f, e := os.Open(abs)
	if e != nil {
		err = e
		return
	}
	sniff := make([]byte, 64<<10)
	n, _ := io.ReadFull(f, sniff)
	comma, _ = resolveDelimiter("", ext, sniff[:n])
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return
	}
	sch, e := datatools.InferCSVSchema(f, comma, 200)
	_ = f.Close()
	if e != nil {
		err = e
		return
	}
	names = make([]string, len(sch.Columns))
	types = make([]string, len(sch.Columns))
	for i, c := range sch.Columns {
		names[i], types[i] = c.Name, "LONGTEXT"
	}
	return
}

// PreviewCsvToSql returns the SQL (CREATE TABLE + INSERTs) for the first rows of
// a CSV/TSV file — a glance before writing the full output.
func (s *Service) PreviewCsvToSql(rel, tableName string, includeCreate bool) (string, error) {
	w := s.beginTransform()
	abs, comma, names, types, err := w.prepCsvConvert(rel)
	if err != nil {
		return "", err
	}
	f, err := os.Open(abs)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opts := datatools.SQLConvertOptions{TableName: tableName, Comma: comma, Columns: names, ColumnTypes: types, IncludeCreate: includeCreate, BatchSize: 500}
	preview, err := datatools.PreviewCSVToSQL(f, opts, 50)
	if err == nil {
		err = w.validate()
	}
	return preview, err
}

// ConvertCsvToSql streams a CSV/TSV into a SQL file (CREATE TABLE + INSERTs) at a
// workspace-relative output path.
func (s *Service) ConvertCsvToSql(parent context.Context, rel, outRel, tableName string, includeCreate bool) (datatools.SQLConvertSummary, error) {
	w := s.beginTransform()
	var sum datatools.SQLConvertSummary
	err := w.runTracked(parent, "csv→sql", "CSV→SQL "+outRel, func(ctx context.Context) error {
		var e error
		sum, e = w.convertCsvToSqlImpl(ctx, rel, outRel, tableName, includeCreate)
		if e != nil {
			return e
		}
		return w.registerArtifact("sql", outRel, []string{rel})
	})
	return sum, err
}

func (w transformWorkspace) convertCsvToSqlImpl(ctx context.Context, rel, outRel, tableName string, includeCreate bool) (datatools.SQLConvertSummary, error) {
	abs, comma, names, types, err := w.prepCsvConvert(rel)
	if err != nil {
		return datatools.SQLConvertSummary{}, err
	}
	in, err := os.Open(abs)
	if err != nil {
		return datatools.SQLConvertSummary{}, err
	}
	defer in.Close()
	out, err := w.newTransformOutput(abs, in, outRel)
	if err != nil {
		return datatools.SQLConvertSummary{}, err
	}
	defer out.abort()
	opts := datatools.SQLConvertOptions{TableName: tableName, Comma: comma, Columns: names, ColumnTypes: types, IncludeCreate: includeCreate, BatchSize: 500}
	sum, cerr := datatools.ConvertCSVToSQL(contextReader{ctx: ctx, r: in}, out, opts)
	if cerr == nil {
		cerr = ctx.Err()
	}
	if cerr == nil {
		cerr = out.commit()
	}
	return sum, cerr
}

// ExtractDumpTable copies one table's statements out of a SQL dump into outRel.
func (s *Service) ExtractDumpTable(parent context.Context, rel, table, outRel string) (DumpExtractResult, error) {
	w := s.beginTransform()
	var res DumpExtractResult
	err := w.runTracked(parent, "dump-extract", "Extract "+table+" → "+outRel, func(ctx context.Context) error {
		var e error
		res, e = w.extractDumpTableImpl(ctx, rel, table, outRel)
		if e != nil {
			return e
		}
		return w.registerArtifact("sql", outRel, []string{rel})
	})
	return res, err
}

func (w transformWorkspace) extractDumpTableImpl(ctx context.Context, rel, table, outRel string) (DumpExtractResult, error) {
	abs, err := paths.Resolve(w.root, rel)
	if err != nil {
		return DumpExtractResult{}, err
	}
	in, err := os.Open(abs)
	if err != nil {
		return DumpExtractResult{}, err
	}
	defer in.Close()
	out, err := w.newTransformOutput(abs, in, outRel)
	if err != nil {
		return DumpExtractResult{}, err
	}
	defer out.abort()
	n, found, err := datatools.ExtractSQLTableContext(ctx, in, table, out)
	if err != nil {
		return DumpExtractResult{}, err
	}
	if !found {
		return DumpExtractResult{}, fmt.Errorf("table %q not found in the dump", table)
	}
	if err := ctx.Err(); err != nil {
		return DumpExtractResult{}, err
	}
	if err := out.commit(); err != nil {
		return DumpExtractResult{}, err
	}
	return DumpExtractResult{Outputs: []string{outRel}, Tables: 1, Bytes: n}, nil
}

// SplitDump writes each table in a SQL dump to outDirRel/<table>.sql.
func (s *Service) SplitDump(parent context.Context, rel, outDirRel string) (DumpExtractResult, error) {
	w := s.beginTransform()
	var res DumpExtractResult
	err := w.runTracked(parent, "dump-split", "Split dump "+rel, func(ctx context.Context) error {
		var e error
		res, e = w.splitDumpImpl(ctx, rel, outDirRel)
		var warning error
		for _, output := range res.Outputs {
			if err := w.registerArtifact("sql", output, []string{rel}); err != nil {
				warning = err
			}
		}
		if e != nil {
			if res.Tables > 0 {
				return fmt.Errorf("split stopped after %d tables in %q (last output %q): %w", res.Tables, outDirRel, res.Outputs[len(res.Outputs)-1], e)
			}
			return e
		}
		return warning
	})
	return res, err
}

func (w transformWorkspace) splitDumpImpl(ctx context.Context, rel, outDirRel string) (DumpExtractResult, error) {
	abs, err := paths.Resolve(w.root, rel)
	if err != nil {
		return DumpExtractResult{}, err
	}
	in, err := os.Open(abs)
	if err != nil {
		return DumpExtractResult{}, err
	}
	defer in.Close()
	before, err := in.Stat()
	if err != nil {
		return DumpExtractResult{}, err
	}
	plan, err := datatools.PlanDumpSplit(ctx, in)
	if err != nil {
		return DumpExtractResult{}, err
	}
	res := DumpExtractResult{Outputs: []string{}}
	if outDirRel == "" {
		outDirRel = "."
	}
	used := map[string]int{}
	for _, table := range plan.Tables {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		outRel := outDirRel + "/" + splitFileName(table.Name, used)
		out, err := w.newTransformOutput(abs, in, outRel)
		if err != nil {
			return res, err
		}
		n, extractErr := plan.WriteTable(ctx, in, table.Name, out)
		if extractErr == nil {
			after, statErr := in.Stat()
			if statErr != nil {
				extractErr = statErr
			} else if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
				extractErr = fmt.Errorf("dump changed during split")
			}
		}
		if extractErr == nil {
			extractErr = ctx.Err()
		}
		if extractErr == nil {
			extractErr = out.commit()
		}
		out.abort()
		if extractErr != nil {
			return res, extractErr
		}
		res.Bytes += n
		res.Tables++
		res.Outputs = append(res.Outputs, outRel)
	}
	return res, nil
}

// TransformDump streams a SQL dump through cleanup presets (remove DEFINER,
// rewrite ENGINE/CHARSET, drop AUTO_INCREMENT, rename a database) into outRel.
func (s *Service) TransformDump(parent context.Context, rel, outRel string, t datatools.DumpTransform) (datatools.DumpTransformSummary, error) {
	w := s.beginTransform()
	var sum datatools.DumpTransformSummary
	err := w.runTracked(parent, "dump-clean", "Clean dump → "+outRel, func(ctx context.Context) error {
		var e error
		sum, e = w.transformDumpImpl(ctx, rel, outRel, t)
		if e != nil {
			return e
		}
		return w.registerArtifact("sql", outRel, []string{rel})
	})
	return sum, err
}

func (w transformWorkspace) transformDumpImpl(ctx context.Context, rel, outRel string, t datatools.DumpTransform) (datatools.DumpTransformSummary, error) {
	abs, err := paths.Resolve(w.root, rel)
	if err != nil {
		return datatools.DumpTransformSummary{}, err
	}
	in, err := os.Open(abs)
	if err != nil {
		return datatools.DumpTransformSummary{}, err
	}
	defer in.Close()
	out, err := w.newTransformOutput(abs, in, outRel)
	if err != nil {
		return datatools.DumpTransformSummary{}, err
	}
	defer out.abort()
	sum, terr := datatools.TransformDumpContext(ctx, in, out, t)
	if terr == nil {
		terr = ctx.Err()
	}
	if terr == nil {
		terr = out.commit()
	}
	return sum, terr
}

// csvComma resolves a CSV/TSV input and detects its delimiter.
func (w transformWorkspace) csvComma(rel string) (abs string, comma rune, err error) {
	abs, err = paths.Resolve(w.root, rel)
	if err != nil {
		return
	}
	ext := strings.ToLower(filepath.Ext(rel))
	if ext != ".csv" && ext != ".tsv" {
		err = fmt.Errorf("expected a CSV/TSV file, not %s", ext)
		return
	}
	f, e := os.Open(abs)
	if e != nil {
		err = e
		return
	}
	sniff := make([]byte, 64<<10)
	n, _ := io.ReadFull(f, sniff)
	comma, _ = resolveDelimiter("", ext, sniff[:n])
	_ = f.Close()
	return
}

// ProjectCsv writes a new CSV/TSV keeping only the named columns, in order.
func (s *Service) ProjectCsv(parent context.Context, rel, outRel string, columns []string) (int64, error) {
	return s.transformCSV(parent, "csv-project", rel, outRel, func(in io.Reader, out io.Writer, comma rune) (int64, error) {
		return datatools.ProjectCSV(in, out, comma, columns)
	})
}

// AddCsvColumn writes a new CSV/TSV with a constant-valued column appended.
func (s *Service) AddCsvColumn(parent context.Context, rel, outRel, name, value string) (int64, error) {
	return s.transformCSV(parent, "csv-add-column", rel, outRel, func(in io.Reader, out io.Writer, comma rune) (int64, error) {
		return datatools.AddCSVColumn(in, out, comma, name, value)
	})
}

func (s *Service) transformCSV(parent context.Context, kind, rel, outRel string, transform func(io.Reader, io.Writer, rune) (int64, error)) (int64, error) {
	w := s.beginTransform()
	var n int64
	err := w.runTracked(parent, kind, "CSV → "+outRel, func(ctx context.Context) error {
		abs, comma, err := w.csvComma(rel)
		if err != nil {
			return err
		}
		in, err := os.Open(abs)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := w.newTransformOutput(abs, in, outRel)
		if err != nil {
			return err
		}
		defer out.abort()
		n, err = transform(contextReader{ctx: ctx, r: in}, out, comma)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := out.commit(); err != nil {
			return err
		}
		return w.registerArtifact("dataset", outRel, []string{rel})
	})
	return n, err
}

// DumpTableToCsv exports plain MySQL VALUES or pg_dump text COPY data at outRel.
func (s *Service) DumpTableToCsv(parent context.Context, rel, table, outRel string) (int64, error) {
	w := s.beginTransform()
	var n int64
	err := w.runTracked(parent, "dump→csv", "Extract "+table+" → "+outRel, func(ctx context.Context) error {
		var e error
		n, e = w.dumpTableToCsvImpl(ctx, rel, table, outRel)
		if e != nil {
			return e
		}
		return w.registerArtifact("dataset", outRel, []string{rel})
	})
	return n, err
}

func (w transformWorkspace) dumpTableToCsvImpl(ctx context.Context, rel, table, outRel string) (int64, error) {
	abs, err := paths.Resolve(w.root, rel)
	if err != nil {
		return 0, err
	}
	in, err := os.Open(abs)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := w.newTransformOutput(abs, in, outRel)
	if err != nil {
		return 0, err
	}
	defer out.abort()
	rows, found, derr := datatools.DumpTableToCSVContext(ctx, in, table, out)
	if derr != nil {
		return rows, derr
	}
	if !found {
		return 0, fmt.Errorf("no INSERT or COPY data found for table %q", table)
	}
	if err := ctx.Err(); err != nil {
		return rows, err
	}
	if err := out.commit(); err != nil {
		return rows, err
	}
	return rows, nil
}

// prepOutput resolves a workspace-relative output path, verifies containment,
// and ensures its parent directory exists. Watcher suppression happens only
// when the staged output is committed, not while an operation can still fail.
func prepOutput(root, outRel string) (string, error) {
	outAbs, err := paths.ResolveEntry(root, outRel)
	if err != nil {
		return "", err
	}
	if err := assertContainedReal(root, filepath.Dir(outAbs)); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(outAbs), 0o755); err != nil {
		return "", err
	}
	return outAbs, nil
}

func splitFileName(name string, used map[string]int) string {
	base := sanitizeFileName(name)
	key := strings.ToLower(base)
	candidate := base
	for used[strings.ToLower(candidate)] != 0 {
		used[key]++
		candidate = fmt.Sprintf("%s_%d", base, used[key])
	}
	used[strings.ToLower(candidate)] = 1
	return candidate + ".sql"
}

func sanitizeFileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "table"
	}
	return out
}
