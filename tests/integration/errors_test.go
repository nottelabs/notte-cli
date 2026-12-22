//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// TestErrorParsing_InvalidBrowserType tests that validation errors show proper messages
func TestErrorParsing_InvalidBrowserType(t *testing.T) {
	// Try to start a session with an invalid browser type
	result := runCLI(t, "sessions", "start", "--browser-type", "invalid-browser")
	requireFailure(t, result)

	// Verify the error message contains useful information
	// The API should return a validation error with details about valid browser types
	if !containsString(result.Stderr, "chromium") && !containsString(result.Stderr, "chrome") {
		t.Errorf("Error message should mention valid browser types, got: %s", result.Stderr)
	}

	// Verify we don't get the old "failed to read response body" error
	if containsString(result.Stderr, "failed to read response body") {
		t.Error("Error message should not contain 'failed to read response body'")
	}

	t.Logf("Got expected error message: %s", result.Stderr)
}

// TestErrorParsing_NonexistentSession tests that 404 errors show proper messages
func TestErrorParsing_NonexistentSession(t *testing.T) {
	// Try to get status of a non-existent session
	result := runCLI(t, "sessions", "status", "--session-id", "nonexistent-session-id-xyz789")
	requireFailure(t, result)

	// Verify we get a proper error (not "failed to read response body")
	if containsString(result.Stderr, "failed to read response body") {
		t.Error("Error message should not contain 'failed to read response body'")
	}

	// Should contain some indication of the error
	if result.Stderr == "" {
		t.Error("Expected error message in stderr")
	}

	t.Logf("Got expected error message: %s", result.Stderr)
}

// TestErrorParsing_NonexistentVault tests that vault not found errors show proper messages
func TestErrorParsing_NonexistentVault(t *testing.T) {
	// Try to get credentials from a non-existent vault
	result := runCLI(t, "vaults", "credentials", "list", "--vault-id", "nonexistent-vault-id-abc123")
	requireFailure(t, result)

	// Verify we get a proper error (not "failed to read response body")
	if containsString(result.Stderr, "failed to read response body") {
		t.Error("Error message should not contain 'failed to read response body'")
	}

	t.Logf("Got expected error message: %s", result.Stderr)
}

// TestErrorParsing_NonexistentPersona tests that persona not found errors show proper messages
func TestErrorParsing_NonexistentPersona(t *testing.T) {
	// Try to get a non-existent persona
	result := runCLI(t, "personas", "show", "--persona-id", "nonexistent-persona-id-def456")
	requireFailure(t, result)

	// Verify we get a proper error (not "failed to read response body")
	if containsString(result.Stderr, "failed to read response body") {
		t.Error("Error message should not contain 'failed to read response body'")
	}

	t.Logf("Got expected error message: %s", result.Stderr)
}

// TestErrorParsing_NonexistentProfile tests that profile not found errors show proper messages
func TestErrorParsing_NonexistentProfile(t *testing.T) {
	// Try to get a non-existent profile
	result := runCLI(t, "profiles", "show", "--profile-id", "nonexistent-profile-id-ghi789")
	requireFailure(t, result)

	// Verify we get a proper error (not "failed to read response body")
	if containsString(result.Stderr, "failed to read response body") {
		t.Error("Error message should not contain 'failed to read response body'")
	}

	t.Logf("Got expected error message: %s", result.Stderr)
}

func TestErrorParsing_InvalidSessionExecuteAction(t *testing.T) {
	// Start a session first
	result := runCLI(t, "sessions", "start")
	if result.ExitCode != 0 {
		t.Skipf("Could not start session for test: %s", result.Stderr)
	}

	// Parse session ID
	var startResp struct {
		SessionID string `json:"session_id"`
	}
	if err := parseJSON(result.Stdout, &startResp); err != nil {
		t.Fatalf("Failed to parse session start response: %v", err)
	}
	sessionID := startResp.SessionID
	defer cleanupSession(t, sessionID)

	// Try to execute an invalid action
	result = runCLI(t, "sessions", "execute", "--session-id", sessionID, "--action", `{"type": "invalid_action_type"}`)
	requireFailure(t, result)

	// Verify we get a proper error (not "failed to read response body")
	if containsString(result.Stderr, "failed to read response body") {
		t.Error("Error message should not contain 'failed to read response body'")
	}

	t.Logf("Got expected error message: %s", result.Stderr)
}

// TestErrorParsing_ValidationErrorContainsDetails tests that validation errors contain helpful details
func TestErrorParsing_ValidationErrorContainsDetails(t *testing.T) {
	// Try to start a session with an invalid browser type "brave"
	result := runCLI(t, "sessions", "start", "--browser-type", "brave")
	requireFailure(t, result)

	// The error should contain information about valid options
	stderr := result.Stderr

	// Check that error mentions at least one valid browser type
	validBrowsers := []string{"chromium", "chrome"}
	foundValidBrowser := false
	for _, browser := range validBrowsers {
		if containsString(stderr, browser) {
			foundValidBrowser = true
			break
		}
	}

	if !foundValidBrowser {
		t.Errorf("Validation error should mention valid browser types, got: %s", stderr)
	}

	// Check that error names the invalid field. The submitted value itself is
	// not echoed back, since request inputs are redacted from validation errors.
	if !containsString(stderr, "browser_type") {
		t.Errorf("Validation error should mention the invalid field 'browser_type', got: %s", stderr)
	}

	t.Logf("Got properly formatted validation error: %s", stderr)
}

// parseJSON is a helper to parse JSON from string
func parseJSON(s string, v interface{}) error {
	return json.Unmarshal([]byte(s), v)
}

// TestErrorParsing_AdvancedStealthNotEnabled checks that a workspace without
// Advanced Stealth gets the API's explanation as a plan limit, not as a
// rejected key. It needs a key whose workspace lacks Advanced Stealth, so it
// runs only when NOTTE_API_KEY_WITHOUT_ADVANCED_STEALTH is set.
func TestErrorParsing_AdvancedStealthNotEnabled(t *testing.T) {
	key := os.Getenv("NOTTE_API_KEY_WITHOUT_ADVANCED_STEALTH")
	if key == "" {
		t.Skip("NOTTE_API_KEY_WITHOUT_ADVANCED_STEALTH is not set")
	}
	t.Setenv("NOTTE_API_KEY", key)

	result := runCLI(t, "sessions", "start", "--advanced-stealth")
	if result.ExitCode == 0 {
		var started struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal([]byte(result.Stdout), &started); err == nil && started.SessionID != "" {
			cleanupSession(t, started.SessionID)
		}
		t.Fatalf("the session started: the key's workspace has Advanced Stealth\nstdout: %s", result.Stdout)
	}

	// `go run` exits 1 whatever the CLI's own exit code, so check the JSON
	// error's code, which names that exit code (unauthorized would be 3).
	var errObj map[string]any
	if err := json.NewDecoder(strings.NewReader(result.Stderr)).Decode(&errObj); err != nil {
		t.Fatalf("stderr is not a JSON error: %v\n%s", err, result.Stderr)
	}
	if errObj["code"] != "plan_limit" {
		t.Errorf("code = %v, want plan_limit", errObj["code"])
	}
	message, _ := errObj["error"].(string)
	if !strings.Contains(message, "Advanced Stealth is not enabled for this workspace") {
		t.Errorf("error = %q, want the API's explanation", message)
	}
	if strings.Contains(message, "authentication error") {
		t.Errorf("error = %q, must not call it an authentication error", message)
	}
}

// TestErrorParsing_ClosedSession: a page action on a stopped session shows the
// API's explanation and next step, not only the "Session closed" label.
func TestErrorParsing_ClosedSession(t *testing.T) {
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

	result = runCLI(t, "sessions", "stop", "--session-id", sessionID)
	requireSuccess(t, result)

	// Right after the stop, the session can still be saving its profile and
	// closing (409): wait until it is closed.
	deadline := time.Now().Add(60 * time.Second)
	for {
		result = runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
		requireFailure(t, result)
		if !containsString(result.Stderr, "409") || time.Now().After(deadline) {
			break
		}
		time.Sleep(2 * time.Second)
	}

	if !containsString(result.Stderr, "410") {
		t.Errorf("Error should name the status 410, got: %s", result.Stderr)
	}
	if !containsString(result.Stderr, "is closed") || !containsString(result.Stderr, "start a new session") {
		t.Errorf("Error should say the session is closed and to start a new one, got: %s", result.Stderr)
	}

	t.Logf("Got expected error message: %s", result.Stderr)
}
