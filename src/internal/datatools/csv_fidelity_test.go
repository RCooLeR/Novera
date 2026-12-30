package datatools

import (
	"fmt"
	"strings"
	"testing"
)

func TestCSVToMySQLPreservesEmbeddedCRLF(t *testing.T) {
	const value = "line one\r\nline two\\with quote'"
	input := "id,note\r\n1,\"" + value + "\"\r\n"
	var output strings.Builder
	summary, err := ConvertCSVToSQL(strings.NewReader(input), &output, SQLConvertOptions{TableName: "t", Columns: []string{"id", "note"}})
	if err != nil || summary.Rows != 1 || !strings.Contains(output.String(), fmt.Sprintf("CONVERT(X'%X' USING utf8mb4)", []byte(value))) {
		t.Fatalf("small-file SQL=%q summary=%+v error=%v", output.String(), summary, err)
	}
}
