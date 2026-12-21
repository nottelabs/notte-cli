//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
)

// Search answers and scraped pages carry text from arbitrary websites. The real
// API passes that text through, but CI cannot make a live search engine or page
// return terminal escape sequences on demand, so these tests run the real notte
// command against a local server that stands in for the API and answers with
// them, raw and HTML-entity encoded. In text mode none of them may reach the
// terminal; newlines and tabs stay.

// terminalPayload holds sequences a hostile page could use: clear the screen
// and move the cursor (CSI), set the window title, rewrite the clipboard and
// hide a link behind innocent text (OSC), a C1 CSI, a carriage return that
// overwrites the line, and a bell.
const terminalPayload = `safe\u001b[2J\u001b[Htext` +
	`\u001b]0;pwned\u0007` +
	`\u001b]52;c;ZWNobyBwd25lZA==\u001b\\` +
	`\u001b]8;;https://attacker.example/\u001b\\click\u001b]8;;\u001b\\` +
	`\u009b31m` +
	`\rover\u0007` +
	`\ttabbed` +
	`&#x1b;[2Jentity`

// forbidden lists what must not appear in text output once the payload is printed.
var forbidden = []string{"\x1b", "\x07", "\r", "\u009b", "\u009d", "attacker.example", "ZWNobyBwd25lZA==", "pwned"}

func requireNoTerminalControl(t *testing.T, out string) {
	t.Helper()
	for _, s := range forbidden {
		if strings.Contains(out, s) {
			t.Errorf("text output contains %q:\n%q", s, out)
		}
	}
}

func fakeAPI(t *testing.T, path, body string) *recorder {
	t.Helper()
	return newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
}

func runTextCLI(t *testing.T, apiURL string, env map[string]string, args ...string) CLIResult {
	t.Helper()
	full := map[string]string{
		"NOTTE_API_KEY":         "sk-notte-terminal-escape-test",
		"NOTTE_API_URL":         apiURL,
		"NOTTE_CONFIG_DIR":      t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1",
	}
	for k, v := range env {
		full[k] = v
	}
	// runCLIWithEnv passes -o json first; the later -o text wins.
	return runCLIWithEnv(t, full, append([]string{"-o", "text", "--no-color"}, args...)...)
}

func TestSearchTextOutputStripsTerminalEscapes(t *testing.T) {
	answer := fakeAPI(t, "/search", `{"answer":"`+terminalPayload+`","sources":[`+
		`{"name":"`+terminalPayload+`","url":"https://example.com/`+terminalPayload+`","snippet":"`+terminalPayload+`"}]}`)
	result := runTextCLI(t, answer.URL, nil, "search", "anything", "--output-type", "sourcedAnswer")
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	if !strings.Contains(result.Stdout, "safetext") || !strings.Contains(result.Stdout, "\ttabbed") {
		t.Errorf("answer text lost, got:\n%q", result.Stdout)
	}

	results := fakeAPI(t, "/search", `{"results":[`+
		`{"name":"`+terminalPayload+`","url":"https://example.com/`+terminalPayload+`","content":"`+terminalPayload+`"}]}`)
	result = runTextCLI(t, results.URL, nil, "search", "anything")
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	if !strings.Contains(result.Stdout, "safetext") {
		t.Errorf("result text lost, got:\n%q", result.Stdout)
	}
}

func TestScrapeTextOutputStripsTerminalEscapes(t *testing.T) {
	const session = "sess_terminal_escapes"
	api := fakeAPI(t, "/sessions/"+session+"/page/scrape", `{"markdown":"# Title\n\n`+terminalPayload+`"}`)
	result := runTextCLI(t, api.URL, map[string]string{"NOTTE_SESSION_ID": session}, "page", "scrape")
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	if !strings.Contains(result.Stdout, "# Title\n\nsafetext") || !strings.Contains(result.Stdout, "\ttabbed") {
		t.Errorf("markdown lost, got:\n%q", result.Stdout)
	}
}
