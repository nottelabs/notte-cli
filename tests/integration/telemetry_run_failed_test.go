//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A rejected function run exits 7 and tells the user why, but its error
// report says only that a run was rejected: the error message is written by
// the function's author and can hold what the function saw while browsing,
// and the run ID would split one failure into many issues.
func TestTelemetryRejectedRunOmitsTheFunctionsError(t *testing.T) {
	t.Setenv("NOTTE_CONFIG_DIR", t.TempDir())
	// Only text canaries: the report also carries a random install UUID, which
	// can contain any run of hex digits.
	const private = "order for Jane Roe at Elm Street"
	path := filepath.Join(t.TempDir(), "rejects.py")
	code := "class OutOfStock(Exception):\n    pass\n\n" +
		"def run() -> str:\n    raise OutOfStock('" + private + "')\n"
	if err := os.WriteFile(path, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	created := runCLI(t, "functions", "create", "--file", path, "--name", "cli-telemetry-rejected-run")
	requireSuccess(t, created)
	var function struct {
		ID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(created.Stdout), &function); err != nil || function.ID == "" {
		t.Fatalf("invalid create response: %s (%v)", created.Stdout, err)
	}
	defer cleanupFunction(t, function.ID)
	requireSuccess(t, runCLI(t, "functions", "configure", "--function-id", function.ID, "--expected-errors", "OutOfStock"))

	sentry := newFakeSentry(t)
	bin := buildRelease(t, sentry.dsn())
	result, _ := runBinary(t, bin, nil, "-o", "json", "functions", "run", "--function-id", function.ID, "--no-stream")
	if result.ExitCode != 7 {
		t.Fatalf("exit code %d, want 7 (run_failed)\nstdout: %s\nstderr: %s", result.ExitCode, result.Stdout, result.Stderr)
	}
	var run struct {
		RunID  string `json:"function_run_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &run); err != nil || run.RunID == "" {
		t.Fatalf("stdout must hold the run: %s (%v)", result.Stdout, err)
	}
	if run.Status != "rejected" {
		t.Fatalf("run status %q, want rejected", run.Status)
	}
	// The user still sees why.
	if !strings.Contains(result.Stderr, private) {
		t.Fatalf("stderr lost the function's error: %s", result.Stderr)
	}

	events, raw := sentry.events(t)
	if len(events) != 1 {
		t.Fatalf("received %d events, want 1", len(events))
	}
	if e := events[0]; e.Tags["command"] != "functions run" || e.Tags["code"] != "run_failed" ||
		len(e.Exception) == 0 || e.Exception[0].Value != "function run rejected" {
		t.Fatalf("unexpected event: tags %v exception %+v", e.Tags, e.Exception)
	}
	for _, leaked := range []string{run.RunID, "Jane Roe", "Elm Street", function.ID} {
		if strings.Contains(raw, leaked) {
			t.Errorf("the report contains %q", leaked)
		}
	}
}
