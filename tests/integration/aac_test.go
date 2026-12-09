//go:build integration

package integration

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This covers connection registration and the hidden session-start option.
// Pairing and credential approval need a running listener and are exercised separately.
func TestBitwardenConnectionLifecycle(t *testing.T) {
	t.Setenv("NOTTE_CONFIG_DIR", t.TempDir())
	t.Setenv("NOTTE_SESSION_ID", "")
	base := strings.TrimRight(os.Getenv("NOTTE_API_URL"), "/")
	if base == "" {
		base = "https://us-staging.notte.cc"
	}
	t.Setenv("NOTTE_API_URL", base)
	status := func() bool {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+"/aac/connection", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+os.Getenv("NOTTE_API_KEY"))
		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("connection status returned HTTP %d", resp.StatusCode)
		}
		var body struct {
			Connected bool `json:"connected"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body.Connected
	}
	if status() {
		t.Fatal("use a dedicated API-key owner with no existing AAC connection; refusing to replace it")
	}

	type startedSession struct {
		SessionID string `json:"session_id"`
	}
	// Register cleanup before asserting a start's outcome, including unexpected
	// successes from the disconnected probe and partially successful batches.
	trackStarted := func(result CLIResult, count int) []startedSession {
		var sessions []startedSession
		if count == 1 {
			var single startedSession
			if err := json.Unmarshal([]byte(result.Stdout), &single); err == nil && single.SessionID != "" {
				sessions = append(sessions, single)
			}
		} else {
			_ = json.Unmarshal([]byte(result.Stdout), &sessions)
		}
		for _, session := range sessions {
			id := session.SessionID
			t.Cleanup(func() { cleanupSession(t, id) })
		}
		return sessions
	}

	// Both starts must carry aac_vault, rather than silently creating ordinary sessions.
	for _, count := range []int{1, 2} {
		result := runCLI(t, "sessions", "start", "--aac-vault", "--count", strconv.Itoa(count))
		trackStarted(result, count)
		requireFailure(t, result)
		if !strings.Contains(result.Stderr, "aac_vault_not_connected") {
			t.Fatalf("expected the API's disconnected-vault error for count %d, got %s", count, result.Stderr)
		}
	}

	// Registration validates the token's format; it does not contact the listener.
	var raw [64]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AAC_TOKEN", hex.EncodeToString(raw[:32])+"_"+hex.EncodeToString(raw[32:]))
	t.Cleanup(func() {
		requireSuccess(t, runCLI(t, "vaults", "disconnect", "--provider", "bitwarden"))
	})
	result := runCLI(t, "vaults", "connect", "--provider", "bitwarden")
	requireSuccess(t, result)
	if !status() {
		t.Fatal("connect did not register the connection")
	}
	if strings.Contains(result.Stdout+result.Stderr, os.Getenv("AAC_TOKEN")) {
		t.Fatal("connect exposed its token")
	}

	for _, count := range []int{1, 2} {
		result := runCLIWithTimeout(t, 120*time.Second, "sessions", "start", "--aac-vault", "--count", strconv.Itoa(count))
		sessions := trackStarted(result, count)
		requireSuccess(t, result)
		if len(sessions) != count {
			t.Fatalf("expected %d session IDs, got %d", count, len(sessions))
		}
		for _, session := range sessions {
			if session.SessionID == "" {
				t.Fatal("start returned an empty session ID")
			}
			requireSuccess(t, runCLI(t, "sessions", "status", "--session-id", session.SessionID))
		}
		// Main's caller-specific session tracking must survive the AAC editor.
		current := runCLI(t, "sessions", "status")
		requireSuccess(t, current)
		if !strings.Contains(current.Stdout, sessions[0].SessionID) {
			t.Fatal("start did not retain its first session as current")
		}
	}

	requireSuccess(t, runCLI(t, "vaults", "disconnect", "--provider", "bitwarden"))
	if status() {
		t.Fatal("disconnect left the connection registered")
	}
}
