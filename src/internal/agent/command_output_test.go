package agent

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"novera/internal/settings"
)

func TestBoundedCommandOutputCapsDuringConcurrentAcquisition(t *testing.T) {
	output := newBoundedCommandOutput(1_000)
	chunk := []byte(strings.Repeat("x", 10_000))
	var writers sync.WaitGroup
	for i := 0; i < 8; i++ {
		writers.Go(func() {
			if n, err := output.Write(chunk); err != nil || n != len(chunk) {
				t.Errorf("Write = (%d, %v), want (%d, nil)", n, err, len(chunk))
			}
		})
	}
	writers.Wait()
	text := output.String()
	if len(text) > 1_100 {
		t.Fatalf("retained output length = %d, want a bounded prefix plus marker", len(text))
	}
	if !strings.Contains(text, "79000 bytes omitted") {
		t.Fatalf("missing exact truncation accounting: %q", text[len(text)-80:])
	}
}

func commandTestService(t *testing.T) *Service {
	t.Helper()
	return &Service{
		ws: trustedTestWorkspace(t),
		settings: staticAgentSettings{value: settings.Settings{Agent: settings.Agent{
			MaxToolOutputChars: 1_000,
		}}},
	}
}

func TestRunCommandReturnsNonzeroExitAsErrorWithBoundedOutput(t *testing.T) {
	s := commandTestService(t)
	command := `printf 'visible-output'; exit 7`
	if runtime.GOOS == "windows" {
		command = `echo visible-output & exit /b 7`
	}
	output, err := s.runCommand(context.Background(), command, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "status 7") {
		t.Fatalf("runCommand error = %v, want status 7", err)
	}
	if !strings.Contains(output, "visible-output") {
		t.Fatalf("runCommand lost bounded failure output: %q", output)
	}
}

func TestRunCommandTimeoutTerminatesOwnedProcessTree(t *testing.T) {
	s := commandTestService(t)
	command := "sleep 30"
	if runtime.GOOS == "windows" {
		command = "ping -n 30 127.0.0.1 >nul"
	}
	started := time.Now()
	_, err := s.runCommand(context.Background(), command, 150*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("runCommand error = %v, want timeout", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("process tree did not terminate promptly: %s", elapsed)
	}
}

func TestCommandOutputRetainsLastFailureAcrossWrites(t *testing.T) {
	output := newBoundedCommandOutput(16)
	for _, chunk := range []string{"first123", "discarded", "final", "123"} {
		if _, err := output.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	got := output.String()
	if !strings.HasPrefix(got, "first123") || !strings.HasSuffix(got, "final123") || !strings.Contains(got, "9 bytes omitted") {
		t.Fatal(got)
	}
}

func TestCommandOutputClipsUTF8Safely(t *testing.T) {
	out := newBoundedCommandOutput(8)
	_, _ = out.Write([]byte("abc…omitted…xyz"))
	if got := out.String(); !strings.HasPrefix(got, "abc\n") || !strings.HasSuffix(got, "\nxyz") || !strings.Contains(got, "13 bytes omitted") {
		t.Fatalf("unexpected truncation %q", got)
	}
}

func TestValidateToolInputArrayElements(t *testing.T) {
	props := strSchema(map[string]any{"columns": map[string]any{"type": "array", "items": prop("name")}}, "columns")
	if err := validateToolInputs("csv_select_columns", props, parseArgs(`{"columns":["a",42]}`)); err == nil {
		t.Fatal("partly invalid column list accepted")
	}
}
