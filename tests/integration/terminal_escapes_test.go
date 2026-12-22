//go:build integration

package integration

import (
	"net/http"
	"regexp"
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
// overwrites the line, a DEL and a bell.
const terminalPayload = `safe\u001b[2J\u001b[Htext` +
	`\u001b]0;pwned\u0007` +
	`\u001b]52;c;ZWNobyBwd25lZA==\u001b\\` +
	`\u001b]8;;https://attacker.example/\u001b\\click\u001b]8;;\u001b\\` +
	`\u009b31m` +
	`\rover\u007f\u0007` +
	`\ttabbed` +
	`&#x1b;[2Jentity`

// rawControls must never reach the terminal. strippedText is what stripping
// the payload's sequences removes; JSON views show it escaped instead.
var (
	rawControls  = []string{"\x1b", "\x07", "\r", "\x7f", "\u009b", "\u009d"}
	strippedText = []string{"attacker.example", "ZWNobyBwd25lZA==", "pwned"}
)

func requireNoTerminalControl(t *testing.T, out string) {
	t.Helper()
	requireNone(t, out, append(rawControls, strippedText...))
}

func requireNone(t *testing.T, out string, forbidden []string) {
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

func TestStructuredSearchTextOutputStripsTerminalEscapes(t *testing.T) {
	api := fakeAPI(t, "/search", `{"data":{"name":"`+terminalPayload+`","name\u001b[2J":"control","name\\x1b[2J":"literal","list":["`+terminalPayload+`"]}}`)
	result := runTextCLI(t, api.URL, nil, "search", "anything", "--output-type", "structured")
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	// Both keys keep their own value: the control-bearing one and the one
	// that only spells it out are quoted differently.
	if !strings.Contains(result.Stdout, "safetext") {
		t.Errorf("value text lost, got:\n%q", result.Stdout)
	}
	for key, value := range map[string]string{`name\x1b[2J`: "control", `name\\x1b[2J`: "literal"} {
		if !regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(key) + `\s+` + value + `$`).MatchString(result.Stdout) {
			t.Errorf("missing %q with value %q in:\n%q", key, value, result.Stdout)
		}
	}
}

func TestInstructedScrapeTextOutputStripsTerminalEscapes(t *testing.T) {
	const session = "sess_terminal_escapes"
	path := "/sessions/" + session + "/page/scrape"
	env := map[string]string{"NOTTE_SESSION_ID": session}

	ok := fakeAPI(t, path, `{"markdown":"","structured":{"success":true,"data":{"title":"`+terminalPayload+`"}}}`)
	result := runTextCLI(t, ok.URL, env, "page", "scrape", "--instructions", "get the title")
	requireSuccess(t, result)
	requireNone(t, result.Stdout, rawControls)
	// DEL and C1 controls are shown as JSON escapes; C0 ones already were.
	if !strings.Contains(result.Stdout, `\u009b31m`) || !strings.Contains(result.Stdout, `\u007f`) || !strings.Contains(result.Stdout, `\u001b[2J`) {
		t.Errorf("structured data not shown escaped, got:\n%q", result.Stdout)
	}

	failed := fakeAPI(t, path, `{"markdown":"","structured":{"success":false,"error":"`+terminalPayload+`"}}`)
	result = runTextCLI(t, failed.URL, env, "page", "scrape", "--instructions", "get the title")
	requireFailure(t, result)
	requireNoTerminalControl(t, result.Stderr)
	if !strings.Contains(result.Stderr, "safetext") {
		t.Errorf("error message lost, got:\n%q", result.Stderr)
	}
}

func TestObserveTextOutputStripsTerminalEscapes(t *testing.T) {
	const session = "sess_terminal_escapes"
	api := fakeAPI(t, "/sessions/"+session+"/page/observe", `{
		"metadata": {"title": "`+terminalPayload+`", "url": "https://example.com/`+terminalPayload+`",
			"tabs": [{"tab_id": 0, "title": "`+terminalPayload+`", "url": "https://example.com/`+terminalPayload+`"},
				{"tab_id": 1, "title": "`+terminalPayload+`", "url": "https://docs.example.com/`+terminalPayload+`"}],
			"viewport": {"scroll_x": 0, "scroll_y": 0, "viewport_width": 1280, "viewport_height": 900, "total_width": 1280, "total_height": 900}},
		"screenshot": {}, "started_at": "2026-11-13T10:00:00Z", "ended_at": "2026-11-13T10:00:01Z",
		"space": {"description": "L1[:]<a href=\"/x\">`+terminalPayload+`</a>\nI1[:]<input type=\"text\" name=\"q\"></input>", "interaction_actions": []},
		"element_states": {"I1": {"value": "`+terminalPayload+`", "invalid": true, "error": "`+terminalPayload+`"}}
	}`)
	result := runTextCLI(t, api.URL, map[string]string{"NOTTE_SESSION_ID": session}, "page", "observe")
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	if !strings.Contains(result.Stdout, `L1[:]<a href="/x">safetext`) || !strings.Contains(result.Stdout, "\ttabbed") {
		t.Errorf("observation text lost, got:\n%q", result.Stdout)
	}
}
