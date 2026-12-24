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

func TestSessionsLifecycle(t *testing.T) {
	// Start a new session
	result := runCLI(t, "sessions", "start")
	requireSuccess(t, result)

	// Parse the response to get session ID
	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil {
		t.Fatalf("Failed to parse session start response: %v", err)
	}
	sessionID := startResp.SessionID
	if sessionID == "" {
		t.Fatal("No session ID returned from start command")
	}
	t.Logf("Started session: %s", sessionID)

	// Ensure cleanup
	defer cleanupSession(t, sessionID)

	// Get session status
	result = runCLI(t, "sessions", "status", "--session-id", sessionID)
	requireSuccess(t, result)
	if !containsString(result.Stdout, sessionID) {
		t.Error("Session status did not contain session ID")
	}

	// List sessions - should include our session
	result = runCLI(t, "sessions", "list")
	requireSuccess(t, result)
	if !containsString(result.Stdout, sessionID) {
		t.Error("Session list did not contain our session")
	}
	t.Log("Session lifecycle test completed successfully")
}

// Not every session can pause, so the API's own answer decides what is checked.
func TestSessionsPauseResume(t *testing.T) {
	type session struct {
		SessionID string `json:"session_id"`
		Status    string `json:"status"`
		Pausable  bool   `json:"pausable"`
		CdpURL    string `json:"cdp_url"`
	}
	read := func(args ...string) session {
		t.Helper()
		result := runCLI(t, args...)
		requireSuccess(t, result)
		var parsed session
		if err := json.Unmarshal([]byte(result.Stdout), &parsed); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return parsed
	}

	started := read("sessions", "start", "--max-duration-minutes", "5")
	defer cleanupSession(t, started.SessionID)

	if result := runCLI(t, "sessions", "resume", started.SessionID); result.ExitCode == 0 || !containsString(result.Stderr, "is not paused") {
		t.Errorf("resuming a running session: exit %d, stderr %q", result.ExitCode, result.Stderr)
	}

	if !read("sessions", "status", started.SessionID).Pausable {
		result := runCLI(t, "sessions", "pause", started.SessionID)
		if result.ExitCode == 0 || !containsString(result.Stderr, "cannot be paused") {
			t.Errorf("pausing a session that cannot: exit %d, stderr %q", result.ExitCode, result.Stderr)
		}
		return
	}

	requireSuccess(t, runCLI(t, "page", "goto", "https://example.com", "--session-id", started.SessionID))
	if paused := read("sessions", "pause", started.SessionID); paused.Status != "paused" {
		t.Errorf("status after pause: %q", paused.Status)
	}
	if status := read("sessions", "status", started.SessionID).Status; status != "paused" {
		t.Errorf("sessions status while paused: %q", status)
	}
	resumed := read("sessions", "resume", started.SessionID)
	if resumed.Status != "active" || resumed.CdpURL == "" || resumed.CdpURL == started.CdpURL {
		t.Errorf("resumed: status %q, new cdp_url %t", resumed.Status, resumed.CdpURL != "" && resumed.CdpURL != started.CdpURL)
	}
	result := runCLI(t, "page", "eval-js", "location.href", "--session-id", started.SessionID)
	requireSuccess(t, result)
	if !containsString(result.Stdout, "https://example.com/") {
		t.Errorf("the page should be where the pause left it: %q", result.Stdout)
	}
}

func TestSessionsStartWithOptions(t *testing.T) {
	// Start session with custom options
	result := runCLI(t, "sessions", "start",
		"--browser-type", "chromium",
		"--idle-timeout-minutes", "5",
		"--max-duration-minutes", "10",
	)
	requireSuccess(t, result)

	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil {
		t.Fatalf("Failed to parse session start response: %v", err)
	}
	sessionID := startResp.SessionID
	if sessionID == "" {
		t.Fatal("No session ID returned from start command")
	}
	t.Logf("Started session with options: %s", sessionID)

	defer cleanupSession(t, sessionID)

	// Verify session is running
	result = runCLI(t, "sessions", "status", "--session-id", sessionID)
	requireSuccess(t, result)
	t.Log("Session with options test completed successfully")
}

func TestSessionsCookies(t *testing.T) {
	// Start a session
	result := runCLI(t, "sessions", "start")
	requireSuccess(t, result)

	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil {
		t.Fatalf("Failed to parse session start response: %v", err)
	}
	sessionID := startResp.SessionID
	defer cleanupSession(t, sessionID)

	// Get cookies (should be empty or minimal initially)
	result = runCLI(t, "sessions", "cookies", "--session-id", sessionID)
	requireSuccess(t, result)
	t.Log("Successfully retrieved session cookies")
}

func TestSessionsObserve(t *testing.T) {
	// Start a session
	result := runCLI(t, "sessions", "start")
	requireSuccess(t, result)

	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil {
		t.Fatalf("Failed to parse session start response: %v", err)
	}
	sessionID := startResp.SessionID
	defer cleanupSession(t, sessionID)

	// Wait a moment for the session to be fully ready
	time.Sleep(2 * time.Second)

	// Navigate to a URL
	result = runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
	requireSuccess(t, result)

	// Observe the page
	result = runCLIWithTimeout(t, 120*time.Second, "sessions", "observe", "--session-id", sessionID)
	requireSuccess(t, result)
	t.Log("Successfully observed page")
}

func TestSessionsScrape(t *testing.T) {
	// Start a session
	result := runCLI(t, "sessions", "start")
	requireSuccess(t, result)

	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil {
		t.Fatalf("Failed to parse session start response: %v", err)
	}
	sessionID := startResp.SessionID
	defer cleanupSession(t, sessionID)

	// Wait a moment for the session to be fully ready
	time.Sleep(2 * time.Second)

	// First navigate to a page
	result = runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
	requireSuccess(t, result)

	result = runCLIWithTimeout(t, 120*time.Second, "sessions", "observe", "--session-id", sessionID)
	requireSuccess(t, result)

	// Scrape the page content
	result = runCLIWithTimeout(t, 120*time.Second, "sessions", "scrape", "--session-id", sessionID)
	requireSuccess(t, result)
	t.Log("Successfully scraped page content")
}

func TestSessionsNetwork(t *testing.T) {
	// Start a session
	result := runCLI(t, "sessions", "start")
	requireSuccess(t, result)

	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil {
		t.Fatalf("Failed to parse session start response: %v", err)
	}
	sessionID := startResp.SessionID
	defer cleanupSession(t, sessionID)

	// Wait a moment for the session to be fully ready
	time.Sleep(2 * time.Second)

	// Navigate to generate some network activity
	result = runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
	requireSuccess(t, result)

	result = runCLIWithTimeout(t, 120*time.Second, "sessions", "observe", "--session-id", sessionID)
	requireSuccess(t, result)

	// Get network logs
	result = runCLI(t, "sessions", "network", "--session-id", sessionID)
	requireSuccess(t, result)
	t.Log("Successfully retrieved network logs")
}

// Failed network log and replay downloads name the stored object without the
// presigned URL's query. The API answers; only the storage requests fail.
func TestSessionsDownloadErrorsOmitThePresignedQuery(t *testing.T) {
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

	unreachable := storageUnreachableEnv(t)

	// Network log batches are uploaded when the session stops: wait until one
	// can be downloaded, then fail its download.
	deadline := time.Now().Add(60 * time.Second)
	for {
		result = runCLI(t, "sessions", "network", "--session-id", sessionID, "--path", t.TempDir())
		requireSuccess(t, result)
		if !strings.Contains(result.Stdout, `"count": 0`) && !strings.Contains(result.Stdout, `"count":0`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("No network log batch to download: %s", result.Stdout)
		}
		time.Sleep(5 * time.Second)
	}
	result = runCLIWithEnv(t, unreachable, "sessions", "network", "--session-id", sessionID, "--path", t.TempDir())
	requireFailure(t, result)
	output := result.Stdout + result.Stderr
	if !strings.Contains(output, "failed to download") {
		t.Fatalf("Expected a network log download error, got: %s", output)
	}
	requireNoPresignedQuery(t, output)

	// The replay is ready a little after the stop; until then the API answers
	// with an error of its own, not a download error.
	deadline = time.Now().Add(120 * time.Second)
	for {
		result = runCLIWithEnvAndTimeout(t, unreachable, 120*time.Second,
			"sessions", "replay", "--session-id", sessionID, "--path", filepath.Join(t.TempDir(), "replay.mp4"))
		requireFailure(t, result)
		output = result.Stdout + result.Stderr
		if strings.Contains(output, "failed to download replay video") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("The replay never reached its download: %s", output)
		}
		time.Sleep(5 * time.Second)
	}
	requireNoPresignedQuery(t, output)
}

func TestSessionsList(t *testing.T) {
	// List sessions - this should always work, even if empty
	result := runCLI(t, "sessions", "list")
	requireSuccess(t, result)
	t.Log("Successfully listed sessions")
}

func TestSessionsReplay(t *testing.T) {
	// Start a session
	result := runCLI(t, "sessions", "start")
	requireSuccess(t, result)

	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil {
		t.Fatalf("Failed to parse session start response: %v", err)
	}
	sessionID := startResp.SessionID
	if sessionID == "" {
		t.Fatal("No session ID returned from start command")
	}
	t.Logf("Started session: %s", sessionID)

	// Safe cleanup — cleanupSession ignores errors if already stopped
	defer cleanupSession(t, sessionID)

	// Wait for session to be fully ready
	time.Sleep(2 * time.Second)

	// Navigate to a page to generate replay content
	result = runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
	requireSuccess(t, result)

	// Stop the session — replay is only available after stop
	result = runCLI(t, "sessions", "stop", "--session-id", sessionID)
	requireSuccess(t, result)
	t.Log("Session stopped, waiting for replay generation...")

	// Wait for replay to be generated
	time.Sleep(10 * time.Second)

	// Download the replay video
	tmpDir := t.TempDir()
	outputPath := filepath.Join(tmpDir, "replay.mp4")
	result = runCLIWithTimeout(t, 120*time.Second, "sessions", "replay", "--session-id", sessionID, "--path", outputPath)
	requireSuccess(t, result)

	// Validate JSON response
	var replayResp struct {
		Success   bool   `json:"success"`
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &replayResp); err != nil {
		t.Fatalf("Failed to parse replay response: %v", err)
	}

	if !replayResp.Success {
		t.Fatal("Replay response indicates failure")
	}
	if replayResp.SessionID != sessionID {
		t.Fatalf("Expected session_id '%s', got '%s'", sessionID, replayResp.SessionID)
	}
	if replayResp.Path == "" {
		t.Fatal("Replay path is empty")
	}

	// Verify the file was actually downloaded
	info, err := os.Stat(outputPath)
	if err != nil {
		t.Fatalf("Replay file not found at %s: %v", outputPath, err)
	}
	if info.Size() == 0 {
		t.Fatal("Replay file is empty")
	}
	t.Logf("Replay video downloaded: %s (%d bytes)", outputPath, info.Size())
}

func TestSessionsStatusNonexistent(t *testing.T) {
	// Try to get status of a non-existent session
	result := runCLI(t, "sessions", "status", "--session-id", "nonexistent-session-id-12345")
	requireFailure(t, result)
	t.Log("Correctly failed to get status of non-existent session")
}

// TestSessionsCodeUnsupportedAction checks that a session code export the API
// cannot produce (501) fails at once with the API's explanation, without the
// retries a 5xx otherwise gets.
func TestSessionsCodeUnsupportedAction(t *testing.T) {
	result := runCLI(t, "sessions", "start")
	requireSuccess(t, result)
	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &startResp); err != nil || startResp.SessionID == "" {
		t.Fatalf("Failed to parse session start response: %v %s", err, result.Stdout)
	}
	sessionID := startResp.SessionID
	defer cleanupSession(t, sessionID)

	result = runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
	requireSuccess(t, result)
	// mouse_move is an action session code export does not support yet.
	result = runCLIWithTimeout(t, 120*time.Second, "sessions", "execute", "--session-id", sessionID,
		"--action", `{"type":"mouse_move","x":10,"y":10}`)
	requireSuccess(t, result)

	// The same CLI start-up and one API round trip, as a baseline for the code request.
	started := time.Now()
	result = runCLIWithTimeout(t, 120*time.Second, "sessions", "status", "--session-id", sessionID)
	requireSuccess(t, result)
	baseline := time.Since(started)

	started = time.Now()
	result = runCLIWithTimeout(t, 120*time.Second, "sessions", "code", "--session-id", sessionID)
	requireFailure(t, result)
	elapsed := time.Since(started)
	if !containsString(result.Stderr, "mouse_move") {
		t.Errorf("expected the API's explanation naming mouse_move, got stderr: %s", result.Stderr)
	}
	// Three retries wait at least 0.75 + 1.5 + 3 s (backoff with -25% jitter), so a
	// margin of 4.5 s over the baseline leaves room for a slower export without
	// letting retries pass.
	if elapsed > baseline+4500*time.Millisecond {
		t.Errorf("sessions code took %s (status took %s): a 501 must not be retried", elapsed, baseline)
	}
}
