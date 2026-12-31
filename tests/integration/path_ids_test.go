//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
)

// TestHandWrittenCommandsRefuseDotIDs checks the commands that build their
// request URL by hand: an ID that is not one path segment fails before any
// request, as it does for the generated client.
func TestHandWrittenCommandsRefuseDotIDs(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "upload.txt")
	if err := os.WriteFile(file, []byte("path id test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "function.py")
	if err := os.WriteFile(script, []byte("def run():\n    return 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"..", "."} {
		commands := [][]string{
			{"files", "list", "--session-id", id},
			{"files", "upload", file, "--session-id", id},
			{"files", "download", "file-id", "--session-id", id},
			{"files", "download", id, "--session-id", "session-id"},
			{"functions", "run", "--function-id", id},
			{"functions", "git", "--function-id", id},
			{"functions", "pull-request", "--function-id", id, "--file", script},
		}
		for _, args := range commands {
			result := runCLI(t, args...)
			requireFailure(t, result)
			if !containsString(result.Stdout+result.Stderr, "invalid path parameter") {
				t.Errorf("notte %v: want an invalid path parameter error\nstdout: %s\nstderr: %s",
					args, result.Stdout, result.Stderr)
			}
		}
	}
}
