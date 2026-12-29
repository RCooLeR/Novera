package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"novera/internal/datatools"
)

const transformTestCSV = "id,name\n1,Ada\n2,Bob\n"

const transformTestMySQLDump = "CREATE TABLE users (id INT, name TEXT);\n" +
	"INSERT INTO users VALUES (1, 'Ada');\n"

const transformTestPGDump = "CREATE TABLE public.users (id integer, name text);\n" +
	"COPY public.users (id, name) FROM stdin;\n" +
	"1\tAda\n" +
	"2\tBob\n" +
	"\\.\n"

func TestLegacyTransformFacadesRejectInputAsOutput(t *testing.T) {
	type transformCase struct {
		name    string
		rel     string
		content string
		run     func(*Service) error
	}
	cases := []transformCase{
		{
			name:    "ConvertCsvToSql",
			rel:     "data.csv",
			content: transformTestCSV,
			run: func(s *Service) error {
				_, err := s.ConvertCsvToSql(t.Context(), "data.csv", "data.csv", "users", true)
				return err
			},
		},
		{
			name:    "ExtractDumpTable",
			rel:     "users.sql",
			content: transformTestMySQLDump,
			run: func(s *Service) error {
				_, err := s.ExtractDumpTable(t.Context(), "users.sql", "users", "users.sql")
				return err
			},
		},
		{
			name:    "SplitDump",
			rel:     "users.sql",
			content: transformTestMySQLDump,
			run: func(s *Service) error {
				// Splitting table users into the workspace root would generate
				// users.sql, which is the input itself.
				_, err := s.SplitDump(t.Context(), "users.sql", ".")
				return err
			},
		},
		{
			name:    "TransformDump",
			rel:     "dump.sql",
			content: transformTestMySQLDump,
			run: func(s *Service) error {
				_, err := s.TransformDump(t.Context(), "dump.sql", "dump.sql", datatools.DumpTransform{RemoveDefiner: true})
				return err
			},
		},
		{
			name:    "ProjectCsv",
			rel:     "data.csv",
			content: transformTestCSV,
			run: func(s *Service) error {
				_, err := s.ProjectCsv(t.Context(), "data.csv", "data.csv", []string{"name"})
				return err
			},
		},
		{
			name:    "AddCsvColumn",
			rel:     "data.csv",
			content: transformTestCSV,
			run: func(s *Service) error {
				_, err := s.AddCsvColumn(t.Context(), "data.csv", "data.csv", "active", "true")
				return err
			},
		},
		{
			name:    "DumpTableToCsv",
			rel:     "dump.sql",
			content: transformTestPGDump,
			run: func(s *Service) error {
				_, err := s.DumpTableToCsv(t.Context(), "dump.sql", "users", "dump.sql")
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			inputPath := filepath.Join(root, tc.rel)
			if err := os.WriteFile(inputPath, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			s := openTransformTestWorkspace(t, root)

			err := tc.run(s)
			if !errors.Is(err, ErrTransformOutputAliasesInput) {
				t.Fatalf("error = %v, want ErrTransformOutputAliasesInput", err)
			}
			assertTransformFileContent(t, inputPath, tc.content)
			assertNoStagedTransformFiles(t, root)
		})
	}
}

func TestTransformOutputRejectsCanonicalAndFilesystemAliases(t *testing.T) {
	t.Run("canonical relative alias", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
			t.Fatal(err)
		}
		inputPath := filepath.Join(root, "nested", "data.csv")
		if err := os.WriteFile(inputPath, []byte(transformTestCSV), 0o644); err != nil {
			t.Fatal(err)
		}
		s := openTransformTestWorkspace(t, root)

		_, err := s.ProjectCsv(t.Context(), "nested/data.csv", "nested/../nested/data.csv", []string{"name"})
		if !errors.Is(err, ErrTransformOutputAliasesInput) {
			t.Fatalf("error = %v, want ErrTransformOutputAliasesInput", err)
		}
		assertTransformFileContent(t, inputPath, transformTestCSV)
	})

	t.Run("symlink alias", func(t *testing.T) {
		root := t.TempDir()
		inputPath := filepath.Join(root, "data.csv")
		if err := os.WriteFile(inputPath, []byte(transformTestCSV), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("data.csv", filepath.Join(root, "alias.csv")); err != nil {
			t.Skipf("symlinks unavailable on this host: %v", err)
		}
		s := openTransformTestWorkspace(t, root)

		_, err := s.ProjectCsv(t.Context(), "data.csv", "alias.csv", []string{"name"})
		if !errors.Is(err, ErrTransformOutputAliasesInput) {
			t.Fatalf("error = %v, want ErrTransformOutputAliasesInput", err)
		}
		assertTransformFileContent(t, inputPath, transformTestCSV)
	})

	t.Run("hard-link alias", func(t *testing.T) {
		root := t.TempDir()
		inputPath := filepath.Join(root, "data.csv")
		aliasPath := filepath.Join(root, "alias.csv")
		if err := os.WriteFile(inputPath, []byte(transformTestCSV), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(inputPath, aliasPath); err != nil {
			t.Skipf("hard links unavailable on this host: %v", err)
		}
		s := openTransformTestWorkspace(t, root)

		_, err := s.ProjectCsv(t.Context(), "data.csv", "alias.csv", []string{"name"})
		if !errors.Is(err, ErrTransformOutputAliasesInput) {
			t.Fatalf("error = %v, want ErrTransformOutputAliasesInput", err)
		}
		assertTransformFileContent(t, inputPath, transformTestCSV)
		assertTransformFileContent(t, aliasPath, transformTestCSV)
	})

	t.Run("Windows case alias", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("case-alias regression is Windows-specific")
		}
		root := t.TempDir()
		inputPath := filepath.Join(root, "Data.csv")
		if err := os.WriteFile(inputPath, []byte(transformTestCSV), 0o644); err != nil {
			t.Fatal(err)
		}
		s := openTransformTestWorkspace(t, root)

		_, err := s.ProjectCsv(t.Context(), "Data.csv", "data.csv", []string{"name"})
		if !errors.Is(err, ErrTransformOutputAliasesInput) {
			t.Fatalf("error = %v, want ErrTransformOutputAliasesInput", err)
		}
		assertTransformFileContent(t, inputPath, transformTestCSV)
	})
}

func TestTransformOutputPublishesOnlyAfterSuccess(t *testing.T) {
	root := t.TempDir()
	inputPath := filepath.Join(root, "data.csv")
	outputPath := filepath.Join(root, "projected.csv")
	if err := os.WriteFile(inputPath, []byte(transformTestCSV), 0o644); err != nil {
		t.Fatal(err)
	}
	s := openTransformTestWorkspace(t, root)

	if _, err := s.ProjectCsv(t.Context(), "data.csv", "projected.csv", []string{"missing"}); err == nil {
		t.Fatal("ProjectCsv succeeded with a missing column")
	}
	if _, err := os.Lstat(outputPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed transform published output: %v", err)
	}
	assertNoStagedTransformFiles(t, root)

	rows, err := s.ProjectCsv(t.Context(), "data.csv", "projected.csv", []string{"name"})
	if err != nil {
		t.Fatalf("successful ProjectCsv: %v", err)
	}
	if rows != 2 {
		t.Fatalf("rows = %d, want 2", rows)
	}
	assertTransformFileContent(t, outputPath, "name\nAda\nBob\n")
	if _, err := s.ProjectCsv(t.Context(), "data.csv", "projected.csv", []string{"id"}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second transform error = %v, want os.ErrExist", err)
	}
	assertTransformFileContent(t, outputPath, "name\nAda\nBob\n")
	assertNoStagedTransformFiles(t, root)
}

func TestExtractDumpTableCollectsSeparatedDDLAndData(t *testing.T) {
	root := t.TempDir()
	dump := "CREATE TABLE public.users (id integer);\n" +
		"CREATE TABLE public.orders (id integer);\n" +
		"COPY public.orders (id) FROM stdin;\n9\n\\.\n" +
		"COPY public.users (id) FROM stdin;\n1\n\\.\n" +
		"INSERT INTO public.users VALUES (2);\n"
	if err := os.WriteFile(filepath.Join(root, "dump.sql"), []byte(dump), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openTransformTestWorkspace(t, root)
	result, err := s.ExtractDumpTable(t.Context(), "dump.sql", "public.users", "users.sql")
	if err != nil {
		t.Fatal(err)
	}
	if result.Tables != 1 || result.Bytes <= 0 {
		t.Fatalf("result = %+v", result)
	}
	got, err := os.ReadFile(filepath.Join(root, "users.sql"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	for _, want := range []string{"CREATE TABLE public.users", "COPY public.users", "\n1\n\\.\n", "INSERT INTO public.users VALUES (2)"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in extracted output:\n%s", want, text)
		}
	}
	if strings.Contains(text, "public.orders") || strings.Contains(text, "\n9\n") {
		t.Fatalf("extracted output contains unrelated table data:\n%s", text)
	}
}

func TestExtractDumpTableDoesNotPublishTruncatedBlock(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "dump.sql"), []byte("COPY public.users (id) FROM stdin;\n1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "users.sql")
	s := openTransformTestWorkspace(t, root)
	if _, err := s.ExtractDumpTable(t.Context(), "dump.sql", "public.users", "users.sql"); err == nil || !strings.Contains(err.Error(), "truncated COPY") {
		t.Fatalf("error = %v, want truncated COPY refusal", err)
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("truncated COPY published output: %v", err)
	}
	assertNoStagedTransformFiles(t, root)
}

func TestSplitDumpUsesStatementOwnershipForEveryTable(t *testing.T) {
	root := t.TempDir()
	dump := "CREATE TABLE public.users (id integer);\n" +
		"CREATE TABLE public.orders (id integer);\n" +
		"INSERT INTO public.orders VALUES (9);\n" +
		"INSERT INTO public.users VALUES (1);\n"
	if err := os.WriteFile(filepath.Join(root, "dump.sql"), []byte(dump), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openTransformTestWorkspace(t, root)
	result, err := s.SplitDump(t.Context(), "dump.sql", "split")
	if err != nil {
		t.Fatal(err)
	}
	if result.Tables != 2 || len(result.Outputs) != 2 {
		t.Fatalf("result = %+v, want two table outputs", result)
	}
	for _, output := range result.Outputs {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(output)))
		if err != nil {
			t.Fatal(err)
		}
		text := string(content)
		switch {
		case strings.Contains(output, "users"):
			if !strings.Contains(text, "public.users") || strings.Contains(text, "public.orders") {
				t.Fatalf("users split has wrong ownership:\n%s", text)
			}
		case strings.Contains(output, "orders"):
			if !strings.Contains(text, "public.orders") || strings.Contains(text, "public.users") {
				t.Fatalf("orders split has wrong ownership:\n%s", text)
			}
		default:
			t.Fatalf("unexpected split output %q", output)
		}
	}
}

func TestTransformOutputUsesPrivateModeForNewFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose POSIX permission bits through Chmod/Stat")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "data.csv"), []byte(transformTestCSV), 0o644); err != nil {
		t.Fatal(err)
	}
	s := openTransformTestWorkspace(t, root)
	if _, err := s.ProjectCsv(t.Context(), "data.csv", "private.csv", []string{"name"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "private.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got&0o077 != 0 {
		t.Fatalf("new transform output mode = %o, must not grant group/other access", got)
	}
}

func TestTransformOutputPreservesExistingZeroMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose POSIX permission bits through Chmod/Stat")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "data.csv"), []byte(transformTestCSV), 0o644); err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(root, "locked.csv")
	if err := os.WriteFile(outputPath, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outputPath, 0); err != nil {
		t.Fatal(err)
	}
	s := openTransformTestWorkspace(t, root)
	if _, err := s.ProjectCsv(t.Context(), "data.csv", "locked.csv", []string{"name"}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("error = %v, want os.ErrExist", err)
	}
	info, err := os.Stat(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0 {
		t.Fatalf("existing output mode changed to %o", got)
	}
}

func TestTransformOutputRejectsRacingDestination(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "data.csv")
	if err := os.WriteFile(source, []byte(transformTestCSV), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openTransformTestWorkspace(t, root)
	in, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := s.beginTransform().newTransformOutput(source, in, "out.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer out.abort()
	if _, err := out.Write([]byte("staged")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out.finalPath, []byte("competing output"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := out.commit(); !errors.Is(err, os.ErrExist) {
		t.Fatalf("commit error = %v, want os.ErrExist", err)
	}
	out.abort()
	assertTransformFileContent(t, out.finalPath, "competing output")
	assertNoStagedTransformFiles(t, root)
}

func TestTransformOutputRejectsWorkspaceSwitch(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	source := filepath.Join(first, "data.csv")
	if err := os.WriteFile(source, []byte(transformTestCSV), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	s := openTransformTestWorkspace(t, first)
	w := s.beginTransform()
	out, err := w.newTransformOutput(source, in, "out.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer out.abort()
	if _, err := s.Open(second); err != nil {
		t.Fatal(err)
	}
	if _, err := w.newTransformOutput(source, in, "new/out.csv"); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("staging in a different workspace: %v", err)
	}
	if _, err := s.Open(first); err != nil {
		t.Fatal(err)
	}
	if err := out.commit(); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("publication after reopening the same workspace: %v", err)
	}
	out.abort()
	for _, dir := range []string{first, second} {
		for _, name := range []string{"out.csv", "new"} {
			if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected %q in %q: %v", name, dir, err)
			}
		}
		assertNoStagedTransformFiles(t, dir)
	}
}

func TestTransformOutputRejectsDanglingDestination(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "data.csv"), []byte(transformTestCSV), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing.csv", filepath.Join(root, "out.csv")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	s := openTransformTestWorkspace(t, root)
	if _, err := s.ProjectCsv(t.Context(), "data.csv", "out.csv", []string{"name"}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("error = %v, want os.ErrExist", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "missing.csv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wrote through dangling link: %v", err)
	}
	assertNoStagedTransformFiles(t, root)
}

func openTransformTestWorkspace(t *testing.T, root string) *Service {
	t.Helper()
	s := New()
	if _, err := s.Open(root); err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	return s
}

func assertTransformFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s content = %q, want %q", path, got, want)
	}
}

func assertNoStagedTransformFiles(t *testing.T, root string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(root, ".novera-transform-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("staged transform files were not cleaned up: %v", matches)
	}
}

func TestSplitDumpDisambiguatesNamesAndKeepsCopyRows(t *testing.T) {
	root := t.TempDir()
	dump := "CREATE TABLE Users (id int); CREATE TABLE users (id int); COPY Users (id) FROM stdin;\r\n1\r\n\\.\r\nINSERT INTO users VALUES (2);"
	if err := os.WriteFile(filepath.Join(root, "dump.sql"), []byte(dump), 0600); err != nil {
		t.Fatal(err)
	}
	s := openTransformTestWorkspace(t, root)
	result, err := s.SplitDump(t.Context(), "dump.sql", "out")
	if err != nil || result.Tables != 2 || result.Outputs[0] != "out/Users.sql" || result.Outputs[1] != "out/users_2.sql" {
		t.Fatalf("%+v %v", result, err)
	}
	for i, want := range []string{"FROM stdin;\r\n1\r\n\\.", "VALUES (2);"} {
		data, err := os.ReadFile(filepath.Join(root, result.Outputs[i]))
		if err != nil || !strings.Contains(string(data), want) {
			t.Fatalf("table %d: %q %v", i, data, err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "second"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "second", "users_2.sql"), []byte("original"), 0400); err != nil {
		t.Fatal(err)
	}
	result, err = s.SplitDump(t.Context(), "dump.sql", "second")
	if err == nil || !strings.Contains(err.Error(), "second/Users.sql") || result.Tables != 1 {
		t.Fatalf("partial result %+v %v", result, err)
	}
}
