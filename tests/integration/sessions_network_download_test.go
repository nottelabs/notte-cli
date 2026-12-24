//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// `sessions network --path <folder>` saves each batch under the last element
// of the key the API sends. A symlink or file already at that name is never
// replaced or followed without --force, and with --force the symlink itself
// is replaced, never the file it points to.
func TestSessionsNetworkDownloadDoesNotFollowSymlink(t *testing.T) {
	result := runCLI(t, "sessions", "start")
	requireSuccess(t, result)
	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil || startResp.SessionID == "" {
		t.Fatalf("Failed to parse session start response: %v: %s", err, result.Stdout)
	}
	sessionID := startResp.SessionID
	defer cleanupSession(t, sessionID)

	time.Sleep(2 * time.Second)
	result = runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
	requireSuccess(t, result)
	// Network logs record XHR and fetch requests: make one.
	result = runCLIWithTimeout(t, 120*time.Second, "page", "eval-js",
		"fetch('https://example.com/?network-log').then(r => r.status)", "--session-id", sessionID)
	requireSuccess(t, result)
	result = runCLI(t, "sessions", "stop", "--session-id", sessionID)
	requireSuccess(t, result)

	// Batches are uploaded when the session stops: download into an empty
	// folder until there is one, to learn the names the API chooses.
	var names []string
	deadline := time.Now().Add(60 * time.Second)
	for {
		probe := t.TempDir()
		result = runCLI(t, "sessions", "network", "--session-id", sessionID, "--path", probe)
		requireSuccess(t, result)
		entries, err := os.ReadDir(probe)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if len(names) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("No network log batch to download: %s", result.Stdout)
		}
		time.Sleep(5 * time.Second)
	}

	// Plant a symlink at every batch name, pointing outside the folder.
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "victim")
	const original = "must not change"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	assertTargetUnchanged := func(t *testing.T) {
		t.Helper()
		if got, err := os.ReadFile(target); err != nil || string(got) != original {
			t.Fatalf("symlink target was written: %q (%v)", got, err)
		}
	}

	result = runCLI(t, "sessions", "network", "--session-id", sessionID, "--path", dir)
	requireFailure(t, result)
	if output := result.Stdout + result.Stderr; !strings.Contains(output, "already exists") || !strings.Contains(output, "--force") {
		t.Fatalf("refusal does not name the existing file and --force: %s", output)
	}
	assertTargetUnchanged(t)

	result = runCLI(t, "sessions", "network", "--session-id", sessionID, "--path", dir, "--force")
	requireSuccess(t, result)
	assertTargetUnchanged(t)
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s is still a symlink after --force", name)
		}
	}
}
