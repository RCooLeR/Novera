package replace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func runSQLPlainReplace(t *testing.T, source, find, replacement string, options BatchOptions) (string, int64, error) {
	t.Helper()
	var output bytes.Buffer
	matches, err := ReplaceSQLPlain(
		context.Background(),
		strings.NewReader(source),
		&output,
		int64(len(source)),
		[]byte(find),
		[]byte(replacement),
		options,
	)
	return output.String(), matches, err
}

func TestSQLReplacementPunctuationAtWordEdges(t *testing.T) {
	for _, tc := range []struct{ input, find, want string }{
		{"http://old/about xhttp://old/", "http://old/", "newabout xhttp://old/"},
		{"abc.old .oldest", ".old", "abcnew .oldest"},
		{"a/old/б", "/old/", "anewб"},
		{"xfoo foo_ foo", "foo", "xfoo foo_ new"},
		{"s:10:\"abc.old zz\";", ".old", "s:9:\"abcnew zz\";"},
	} {
		got, n, err := runSQLPlainReplace(t, "SELECT '"+tc.input+"';", tc.find, "new", BatchOptions{WholeWord: true})
		if err != nil || n != 1 || got != "SELECT '"+tc.want+"';" {
			t.Fatalf("replaced %q with %q, n=%d, %v", tc.input, got, n, err)
		}
	}
}

func TestSQLReplacementReportsSpecificFailureOffsets(t *testing.T) {
	for _, tc := range []struct{ tail, reason string }{
		{"/* old", "unterminated block comment"},
		{"\"old", "unterminated quoted region"},
		{"'old", "unterminated string"},
		{"'s:99:\"old\";'", "declared string length"},
		{"$тег$old$тег$", "dollar quote"},
		{"--1 + 'old';", "double dash"},
		{"#>> 'old';", "hash operator"},
	} {
		_, _, err := runSQLPlainReplace(t, "SELECT "+tc.tail, "old", "new", BatchOptions{})
		if err == nil || !strings.Contains(err.Error(), "byte 7") || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%q: expected reason and offset, got %v", tc.tail, err)
		}
	}
}

func TestSQLPlainReplaceNestedStringsAndIdentity(t *testing.T) {
	wrap := func(v string) string { return fmt.Sprintf(`s:%d:"%s";`, len(v), v) }
	sql := func(v string) string { return "INSERT INTO t VALUES ('" + v + "');" }
	for _, tc := range []struct{ source, want string }{
		{wrap(wrap("old")), wrap(wrap("longer"))},
		{wrap(`a:1:{s:3:"old";s:3:"old";}`), wrap(`a:1:{s:3:"old";s:6:"longer";}`)},
		{`O:3:"old":1:{s:3:"old";s:3:"old";}`, `O:3:"old":1:{s:3:"old";s:6:"longer";}`},
		{`a:2:{s:3:"old";s:3:"old";s:6:"longer";i:2;}`, `a:2:{s:3:"old";s:6:"longer";s:6:"longer";i:2;}`},
	} {
		got, n, err := runSQLPlainReplace(t, sql(tc.source), "old", "longer", BatchOptions{})
		if err != nil || got != sql(tc.want) || n != 1 {
			t.Fatalf("%s: got %q, %d replacements, err %v", tc.source, got, n, err)
		}
	}
	for _, tc := range []struct{ value, find string }{
		{wrap(`s:99:"old";`), "old"},
		{wrap(`s:3:"old";extra`), "old"},
		{wrap("YToxOntzOjM6InVybCI7czoxNToiaHR0cDovL29sZC50ZXN0Ijt9"), "YTox"},
		{wrap("733A333A226F6C64223B"), "733A"},
	} {
		_, _, err := runSQLPlainReplace(t, sql(tc.value), tc.find, "longer", BatchOptions{})
		if !errors.Is(err, ErrUnsupportedPHPSerializedData) || !strings.Contains(err.Error(), "byte 22") {
			t.Fatalf("%s: missing nested serialization refusal or offset: %v", tc.value, err)
		}
	}
}

func TestSQLPlainReplaceRecognizesEscapedDumpLiterals(t *testing.T) {
	const body = `INSERT INTO t VALUES ('a:1:{s:3:\"url\";s:15:\"http://old.test\";}','line\nold.test\'s\\path',_binary 'old.test',_binary'old.test');`
	const want = `INSERT INTO t VALUES ('a:1:{s:3:\"url\";s:18:\"http://new.example\";}','line\nnew.example''s\\path',_binary 'old.test',_binary'old.test');`
	for _, prefix := range []string{
		"-- MySQL dump 10.13  Distrib 8.0\n",
		"/*M!999999\\- enable the sandbox mode */ \r\n-- MariaDB dump 10.19\r\n",
	} {
		got, n, err := runSQLPlainReplace(t, prefix+body, "old.test", "new.example", BatchOptions{})
		if err != nil || got != prefix+want || n != 2 {
			t.Fatalf("got %q, replacements %d, err %v", got, n, err)
		}
	}
}

func TestSQLPlainReplaceRejectsAmbiguousEscapeModesAndInvalidUTF8(t *testing.T) {
	for _, source := range []string{
		"INSERT INTO t VALUES('C:\\','a/');\nINSERT INTO old(id) VALUES('#x');\n",
		"SELECT \"a\\\", 'old' FROM t;",
		"-- MySQL dump 10.13\n/*!40101 SET SQL_MODE='NO_BACKSLASH_ESCAPES' */; SELECT 'old';",
		"-- MariaDB dump 10.19\n/*M!40101 SET SQL_MODE='NO_BACKSLASH_ESCAPES' */; SELECT 'old';",
	} {
		_, _, err := runSQLPlainReplace(t, source, "old", "new", BatchOptions{})
		if !errors.Is(err, ErrUnsupportedSQLReplaceContext) || !strings.Contains(err.Error(), "byte ") {
			t.Fatalf("source %q: error %v", source, err)
		}
	}
	for _, length := range []int{0, 4094, 1 << 20} {
		_, _, err := runSQLPlainReplace(t, strings.Repeat(" ", length)+"SELECT 'old\xff';", "old", "new", BatchOptions{})
		if err == nil || !strings.Contains(err.Error(), "UTF-8") {
			t.Fatalf("invalid UTF-8 after %d bytes accepted: %v", length, err)
		}
	}
}

func TestSQLPlainReplaceRecountsPHPSerializedLengths(t *testing.T) {
	source := "INSERT INTO wp_options VALUES ('a:2:{s:3:\"url\";s:15:\"http://old.test\";s:5:\"emoji\";s:4:\"\xf0\x9f\x98\x80\";}');\n"
	want := "INSERT INTO wp_options VALUES ('a:2:{s:3:\"url\";s:18:\"http://new.example\";s:5:\"emoji\";s:4:\"\xf0\x9f\x98\x80\";}');\n"

	got, matches, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{ChunkSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	if matches != 1 {
		t.Fatalf("matches = %d, want 1", matches)
	}
	if got != want {
		t.Fatalf("output mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestSQLPlainReplacePreservesQuotedTextInCommentsAndIdentifiers(t *testing.T) {
	source := "-- 'http://old.test' stays\n" +
		"# 'http://old.test' also stays\n" +
		"/* outer 'http://old.test' /* nested 'http://old.test' */ still comment */\n" +
		"CREATE TABLE `old.test` ([old.test] text, \"old.test\" text);\n" +
		"INSERT INTO `old.test` VALUES ('http://old.test');\n"
	want := strings.Replace(source, "VALUES ('http://old.test')", "VALUES ('http://new.example')", 1)

	got, matches, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if matches != 1 {
		t.Fatalf("matches = %d, want 1", matches)
	}
	if got != want {
		t.Fatalf("output mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestSQLPlainReplaceCopiesUntouchedLiteralByteForByte(t *testing.T) {
	source := "INSERT INTO t VALUES ('keep\\\\path\\nverbatim', 'http://old.test', X'6f6c642e74657374');\n"
	want := "INSERT INTO t VALUES ('keep\\\\path\\nverbatim', 'http://new.example', X'6f6c642e74657374');\n"

	got, matches, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if matches != 1 {
		t.Fatalf("matches = %d, want 1", matches)
	}
	if got != want {
		t.Fatalf("output mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestSQLPlainReplaceRejectsChangedBackslashEscapedLiteral(t *testing.T) {
	source := "INSERT INTO t VALUES ('prefix\\\\http://old.test');\n"
	_, _, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{})
	if !errors.Is(err, ErrUnsupportedSQLReplaceContext) {
		t.Fatalf("error = %v, want ErrUnsupportedSQLReplaceContext", err)
	}
}

func TestSQLPlainReplaceRejectsMalformedAndOverflowingSerializedLengths(t *testing.T) {
	tests := []string{
		"INSERT INTO t VALUES ('s:99:\"http://old.test\";');\n",
		"INSERT INTO t VALUES ('s:999999999999999999999999999999999999:\"http://old.test\";');\n",
		"INSERT INTO t VALUES ('a:999999999999999999999999999999999999:{s:15:\"http://old.test\";}');\n",
		"INSERT INTO t VALUES ('O:999999999999999999999999999999999999:\"old.test\":0:{}');\n",
	}
	for _, source := range tests {
		_, _, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{})
		if !errors.Is(err, ErrUnsupportedPHPSerializedData) {
			t.Fatalf("source %q: error = %v, want ErrUnsupportedPHPSerializedData", source, err)
		}
	}
}

func TestSQLPlainReplaceRejectsExcessiveSerializedDepth(t *testing.T) {
	value := `s:15:"http://old.test";`
	for index := 0; index < maxPHPSerializedDepth+2; index++ {
		value = "a:1:{i:0;" + value + "}"
	}
	source := "INSERT INTO t VALUES ('" + value + "');\n"

	_, _, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{})
	if !errors.Is(err, ErrUnsupportedPHPSerializedData) {
		t.Fatalf("error = %v, want ErrUnsupportedPHPSerializedData", err)
	}
}

func TestSQLPlainReplaceRejectsOpaqueCustomSerializedPayload(t *testing.T) {
	source := "INSERT INTO t VALUES ('C:4:\"Demo\":15:{http://old.test}');\n"
	_, _, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{})
	if !errors.Is(err, ErrUnsupportedPHPSerializedData) {
		t.Fatalf("error = %v, want ErrUnsupportedPHPSerializedData", err)
	}
}

func TestSQLPlainReplaceBoundsDenseExpansionBeforeAllocation(t *testing.T) {
	replacement := strings.Repeat("x", MaxSQLReplaceReplacementBytes)
	source := "INSERT INTO t VALUES ('aaaaa');\n"
	_, _, err := runSQLPlainReplace(t, source, "a", replacement, BatchOptions{})
	if !errors.Is(err, ErrSQLReplaceResourceLimit) {
		t.Fatalf("error = %v, want ErrSQLReplaceResourceLimit", err)
	}
}

func TestSQLPlainReplaceRejectsUnsupportedSQLContexts(t *testing.T) {
	tests := []string{
		"DELIMITER $$\nCREATE PROCEDURE p() BEGIN SELECT 'http://old.test'; END$$\n",
		"SET sql_mode='NO_BACKSLASH_ESCAPES';\nINSERT INTO t VALUES ('http://old.test');\n",
		"COPY imported(value) FROM STDIN;\nhttp://old.test\n\\.\n",
		"DO $body$ BEGIN RAISE NOTICE 'http://old.test'; END $body$;\n",
		"INSERT INTO t VALUES (E'http://old.test');\n",
	}
	for _, source := range tests {
		_, _, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{})
		if !errors.Is(err, ErrUnsupportedSQLReplaceContext) {
			t.Fatalf("source %q: error = %v, want ErrUnsupportedSQLReplaceContext", source, err)
		}
	}
}

func TestSQLPlainReplaceCaseInsensitiveWholeWordInsideSerialization(t *testing.T) {
	source := "INSERT INTO t VALUES ('a:2:{s:3:\"one\";s:15:\"OLD.TEST suffix\";s:3:\"two\";s:14:\"xOLD.TESTvalue\";}');\n"
	want := "INSERT INTO t VALUES ('a:2:{s:3:\"one\";s:18:\"new.example suffix\";s:3:\"two\";s:14:\"xOLD.TESTvalue\";}');\n"

	got, matches, err := runSQLPlainReplace(t, source, "old.test", "new.example", BatchOptions{CaseInsensitive: true, WholeWord: true})
	if err != nil {
		t.Fatal(err)
	}
	if matches != 1 {
		t.Fatalf("matches = %d, want 1", matches)
	}
	if got != want {
		t.Fatalf("output mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestSQLPlainReplaceRejectsEncodedSerializedPayloadWhenRawEncodingWouldChange(t *testing.T) {
	tests := []struct {
		source string
		find   string
	}{
		{"INSERT INTO t VALUES ('YToxOntzOjM6InVybCI7czoxNToiaHR0cDovL29sZC50ZXN0Ijt9');\n", "YTox"},
		{"INSERT INTO t VALUES ('613A313A7B733A333A2275726C223B733A31353A22687474703A2F2F6F6C642E74657374223B7D');\n", "613A"},
	}
	for _, test := range tests {
		_, _, err := runSQLPlainReplace(t, test.source, test.find, "changed", BatchOptions{})
		if !errors.Is(err, ErrUnsupportedPHPSerializedData) {
			t.Fatalf("error = %v, want ErrUnsupportedPHPSerializedData", err)
		}
	}
}

func TestSQLPlainReplaceHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	_, err := ReplaceSQLPlain(ctx, strings.NewReader("SELECT 'old';"), &output, 13, []byte("old"), []byte("new"), BatchOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if output.Len() != 0 {
		t.Fatalf("wrote %d bytes after pre-cancellation", output.Len())
	}
}

func TestSQLReplaceRecognizesDirectiveTokens(t *testing.T) {
	sql := "CREATE TABLE t (photocopy INT); INSERT INTO t VALUES ('NO_BACKSLASH_ESCAPES old', _binary 'old');"
	got, count, err := runSQLPlainReplace(t, sql, "old", "new", BatchOptions{})
	if err != nil || count != 1 || !strings.Contains(got, "NO_BACKSLASH_ESCAPES new', _binary 'old'") {
		t.Fatalf("%q %d %v", got, count, err)
	}
	for _, prefix := range []string{"CREATE TEMP TRIGGER", "CREATE  TRIGGER", "CREATE /* note */ TRIGGER"} {
		if _, _, err := runSQLPlainReplace(t, prefix+" tr AFTER INSERT ON t BEGIN SELECT 'old'; END;", "old", "new", BatchOptions{}); err == nil {
			t.Fatalf("accepted %q", prefix)
		}
	}
}
