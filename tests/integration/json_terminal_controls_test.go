//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// JSON output may still be printed to a terminal. encoding/json escapes C0
// controls but leaves DEL and the C1 controls (U+009B, an 8-bit CSI) as they
// are, so the real notte command runs against a local server that stands in
// for the API and answers with them.

// requireNoRawControl fails when out holds any control a terminal acts on.
// Newlines end JSON lines and stay.
func requireNoRawControl(t *testing.T, out string) {
	t.Helper()
	for _, r := range out {
		if r != '\n' && (r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)) {
			t.Errorf("output holds control %U:\n%q", r, out)
			return
		}
	}
}

func TestJSONOutputEscapesDELAndC1Controls(t *testing.T) {
	api := fakeAPI(t, "/secrets/API_KEY", `{"value":"`+terminalPayload+`"}`)
	result := runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY": "sk-notte-terminal-escape-test", "NOTTE_API_URL": api.URL,
		"NOTTE_CONFIG_DIR": t.TempDir(), "NOTTE_NO_UPDATE_CHECK": "1",
	}, "functions", "secrets", "get", "API_KEY")
	requireSuccess(t, result)
	requireNoRawControl(t, result.Stdout)
	var got, want struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &got); err != nil {
		t.Fatalf("not JSON: %v\n%q", err, result.Stdout)
	}
	_ = json.Unmarshal([]byte(`{"value":"`+terminalPayload+`"}`), &want)
	if got.Value != want.Value {
		t.Errorf("value = %q, want %q", got.Value, want.Value)
	}
}

// A search body that is not a JSON object is printed as a JSON string in JSON
// mode, so the output is JSON and its controls are escaped.
func TestSearchJSONOutputEncodesNonJSONBody(t *testing.T) {
	const body = "upstream\x1b]52;c;ZWNobw==\x07 down\u009b2J\x7f"
	api := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	result := runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY": "sk-notte-terminal-escape-test", "NOTTE_API_URL": api.URL,
		"NOTTE_CONFIG_DIR": t.TempDir(), "NOTTE_NO_UPDATE_CHECK": "1",
	}, "search", "anything")
	requireSuccess(t, result)
	requireNoRawControl(t, result.Stdout)
	var got string
	if err := json.Unmarshal([]byte(result.Stdout), &got); err != nil || got != body {
		t.Errorf("stdout %q should be the body as a JSON string (%v)", result.Stdout, err)
	}
}

// After `functions update`, the warning about schedules that no longer match
// the function's inputs quotes the schedules, which any workspace member can
// write.
func TestFunctionUpdateScheduleWarningStripsTerminalEscapes(t *testing.T) {
	const function = "fn_terminal_escapes"
	api := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/functions/" + function:
			_, _ = w.Write([]byte(`{"function_id":"` + function + `","latest_version":"2","status":"active",` +
				`"created_at":"2026-12-22T09:00:00Z","updated_at":"2026-12-22T09:00:00Z","versions":["1","2"],` +
				`"variables":[{"name":"limit","default":"10"}]}`))
		case "/functions/" + function + "/schedules":
			_, _ = w.Write([]byte(`{"schedules":[{"schedule_id":"s1","cron":"0 9 ? * * *` + terminalPayload + `",` +
				`"variables":{"zip` + terminalPayload + `":"100"}}],"state":"enabled"}`))
		default:
			http.NotFound(w, r)
		}
	})
	file := filepath.Join(t.TempDir(), "function.py")
	if err := os.WriteFile(file, []byte("def run():\n    return 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := runTextCLI(t, api.URL, nil, "functions", "update", "--function-id", function, "--file", file)
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stderr)
	if !strings.Contains(result.Stderr, "s1 (0 9 ? * * *safetext") || !strings.Contains(result.Stderr, "no longer takes zipsafetext") {
		t.Errorf("warning lost, got:\n%q", result.Stderr)
	}
}
