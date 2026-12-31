//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Function code, replay videos and network log batches are downloaded from
// presigned storage URLs the API returns. Storage serves the object itself and
// never redirects, so CI cannot make the real API send such a URL: these tests
// run the real notte command against a local server that stands in for the
// API and for storage, whose download URLs redirect to a third server. Manual
// check against the real API: `notte functions download`, `notte sessions
// replay` and `notte sessions network --path` still save their files.
func TestPresignedDownloadsDoNotFollowRedirects(t *testing.T) {
	internal := newRecorder(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("internal-marker"))
	})
	const sessionID = "sess_presigned_redirect"
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/functions/fn_presigned_redirect":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"function_id": "fn_presigned_redirect", "latest_version": "1",
				"created_at": "2026-12-29T00:00:00Z", "url": server.URL + "/storage/code.py",
			})
		case r.URL.Path == "/sessions/"+sessionID+"/replay":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"expires_at": "2026-12-29T01:00:00Z", "mp4_url": server.URL + "/storage/replay.mp4",
			})
		case r.URL.Path == "/sessions/"+sessionID+"/network/logs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session_id": sessionID, "total_batch_count": 1,
				"batches": []map[string]any{{
					"key":          "sessions/" + sessionID + "/network/batch_0001.json",
					"download_url": server.URL + "/storage/batch_0001.json",
					"size":         4,
				}},
			})
		case strings.HasPrefix(r.URL.Path, "/storage/"):
			http.Redirect(w, r, internal.URL+"/internal"+r.URL.Path, http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	env := map[string]string{
		"NOTTE_API_KEY":         "sk-notte-presigned-redirect-test",
		"NOTTE_API_URL":         server.URL,
		"NOTTE_CONFIG_DIR":      t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1",
	}
	dir := t.TempDir()
	const refusal = "refusing to follow a redirect from a presigned download URL"

	result := runCLIWithEnv(t, env, "functions", "download", filepath.Join(dir, "code.py"), "--function-id", "fn_presigned_redirect")
	requireFailure(t, result)
	if !strings.Contains(result.Stdout+result.Stderr, refusal) {
		t.Errorf("functions download: refusal not reported: %s %s", result.Stdout, result.Stderr)
	}

	result = runCLIWithEnv(t, env, "sessions", "replay", "--session-id", sessionID, "--path", filepath.Join(dir, "replay.mp4"))
	requireFailure(t, result)
	if !strings.Contains(result.Stdout+result.Stderr, refusal) {
		t.Errorf("sessions replay: refusal not reported: %s %s", result.Stdout, result.Stderr)
	}

	result = runCLIWithEnv(t, env, "sessions", "network", "--session-id", sessionID, "--path", dir)
	requireFailure(t, result)
	if !strings.Contains(result.Stdout+result.Stderr, refusal) {
		t.Errorf("sessions network: refusal not reported: %s %s", result.Stdout, result.Stderr)
	}

	if got := internal.recorded(); len(got) != 0 {
		t.Fatalf("the redirect target was requested: %+v", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("files were saved from the redirect target: %v", entries)
	}
}

// A presigned URL on plain HTTP is refused before any request, unless it names
// a loopback host (local development).
func TestPresignedDownloadRefusesPlainHTTPURL(t *testing.T) {
	const sessionID = "sess_presigned_http"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sessions/"+sessionID+"/replay" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"expires_at": "2026-12-29T01:00:00Z", "mp4_url": "http://files.invalid/replay.mp4?X-Amz-Signature=SECRET",
		})
	}))
	t.Cleanup(server.Close)

	result := runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY":         "sk-notte-presigned-http-test",
		"NOTTE_API_URL":         server.URL,
		"NOTTE_CONFIG_DIR":      t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1",
	}, "sessions", "replay", "--session-id", sessionID, "--path", filepath.Join(t.TempDir(), "replay.mp4"))
	requireFailure(t, result)
	output := result.Stdout + result.Stderr
	if !strings.Contains(output, "refusing to download from an insecure URL: http://files.invalid") {
		t.Fatalf("insecure URL not refused: %s", output)
	}
	if strings.Contains(output, "SECRET") {
		t.Fatalf("the error leaks the signature: %s", output)
	}
}
