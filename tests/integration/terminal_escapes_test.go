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
// overwrites the line, a DEL and a bell, and an 8-bit OSC ended by an 8-bit ST.
// Unicode format characters follow the first sequence: a right-to-left
// override, an isolate and a mark reorder the text around them, and a
// zero-width space and joiner, a byte order mark and a tag character are
// invisible. The 8-bit controls and format characters are written as JSON
// escapes; the CLI gets the code points.
const terminalPayload = `safe\u001b[2J\u202e\u2066\u200f\u200b\u200d\ufeff\udb40\udc41\u001b[Htext` +
	`\u001b]0;pwned\u0007` +
	`\u001b]52;c;ZWNobyBwd25lZA==\u001b\\` +
	`\u001b]8;;https://attacker.example/\u001b\\click\u001b]8;;\u001b\\` +
	`\u009b31m` +
	`\u009d0;c1title\u009c` +
	`\rover\u007f\u0007` +
	`\ttabbed` +
	`&#x1b;[2Jentity`

// rawControls must never reach the terminal. strippedText is what stripping
// the payload's sequences removes; JSON views show it escaped instead.
var (
	rawControls = []string{
		"\x1b", "\x07", "\r", "\x7f", "\u009b", "\u009d", "\u009c",
		"\u202e", "\u2066", "\u200f", "\u200b", "\u200d", "\ufeff", "\U000E0041",
	}
	strippedText = []string{"attacker.example", "ZWNobyBwd25lZA==", "pwned", "c1title"}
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
	// DEL, C1 controls and format characters are shown as JSON escapes; C0
	// ones already were.
	if !strings.Contains(result.Stdout, `\u009b31m`) || !strings.Contains(result.Stdout, `\u007f`) || !strings.Contains(result.Stdout, `\u001b[2J`) ||
		!strings.Contains(result.Stdout, `\u202e\u2066\u200f\u200b\u200d\ufeff\udb40\udc41`) {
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

// A persona's emails and texts are written by whoever knows its address or
// number, and reading a code out of them is what these commands are for.
func TestPersonaMessagesTextOutputStripsTerminalEscapes(t *testing.T) {
	const persona = "persona_terminal_escapes"
	// Without hyperlinks the attachment is shown by its address, so any escape
	// sequence in the output would have come from the message.
	env := map[string]string{"FORCE_HYPERLINK": "0"}

	emails := fakeAPI(t, "/personas/"+persona+"/emails", `[{"email_id":"e-1","created_at":"2026-12-22T09:00:00Z",`+
		`"subject":"`+terminalPayload+`","sender_name":"`+terminalPayload+`","sender_email":"a@example.com`+terminalPayload+`",`+
		`"text_content":"Your code is 204815`+terminalPayload+`",`+
		`"attachments":[{"filename":"invoice`+terminalPayload+`.pdf","download_url":"https://files.example/1`+terminalPayload+`","content_type":"application/pdf","size_bytes":10}]},`+
		`{"email_id":"e-2","created_at":"2026-12-22T09:00:00Z","subject":"html","html_content":"<p>`+terminalPayload+`</p>"}]`)
	result := runTextCLI(t, emails.URL, env, "personas", "emails", "--persona-id", persona)
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	if !strings.Contains(result.Stdout, "Your code is 204815safetext") || !strings.Contains(result.Stdout, "<p>safetext") {
		t.Errorf("email text lost, got:\n%q", result.Stdout)
	}

	sms := fakeAPI(t, "/personas/"+persona+"/sms", `[{"sms_id":"sms-1","created_at":"2026-12-22T09:00:00Z",`+
		`"sender":"+1555`+terminalPayload+`","body":"code 481920 `+terminalPayload+`"}]`)
	result = runTextCLI(t, sms.URL, env, "personas", "sms", "--persona-id", persona)
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	if !strings.Contains(result.Stdout, "code 481920 safetext") {
		t.Errorf("message text lost, got:\n%q", result.Stdout)
	}
}

// eval-js prints the page's value bare, for piping; text mode strips it as it
// strips scraped text, and -o json keeps it byte for byte.
func TestEvalJSTextOutputStripsTerminalEscapes(t *testing.T) {
	const session = "sess_terminal_escapes"
	api := fakeAPI(t, "/sessions/"+session+"/page/execute", `{"action":{"type":"evaluate_js"},"success":true,`+
		`"message":"Evaluated `+terminalPayload+`","data":{"markdown":"`+terminalPayload+`"},`+
		`"session":{"session_id":"`+session+`","status":"ACTIVE"}}`)
	env := map[string]string{"NOTTE_SESSION_ID": session}
	result := runTextCLI(t, api.URL, env, "page", "eval-js", "document.title")
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	requireNoTerminalControl(t, result.Stderr)
	if !strings.HasPrefix(result.Stdout, "safetext") || !strings.Contains(result.Stdout, "\ttabbed") || !strings.Contains(result.Stderr, "Evaluated safetext") {
		t.Errorf("value lost, stdout:\n%q\nstderr:\n%q", result.Stdout, result.Stderr)
	}

	result = runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY": "sk-notte-terminal-escape-test", "NOTTE_API_URL": api.URL, "NOTTE_CONFIG_DIR": t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1", "NOTTE_SESSION_ID": session,
	}, "page", "eval-js", "document.title")
	requireSuccess(t, result)
	if !strings.Contains(result.Stdout, `\u001b]52;c;ZWNobyBwd25lZA==`) {
		t.Errorf("JSON output changed the value, got:\n%q", result.Stdout)
	}
}

// File names come from the site the browser downloaded them from.
func TestFilesListTextOutputStripsTerminalEscapes(t *testing.T) {
	const session = "sess_terminal_escapes"
	api := fakeAPI(t, "/sessions/"+session+"/files", `{"files":[{"id":"f-1","session_id":"`+session+`","filename":"report`+terminalPayload+`.pdf",`+
		`"mime_type":"application/pdf`+terminalPayload+`","size":10,"created_at":"2026-12-22T09:00:00Z","expires_at":"2026-12-23T09:00:00Z","source":"session_download"}],`+
		`"total":1,"limit":1000,"offset":0}`)
	result := runTextCLI(t, api.URL, map[string]string{"NOTTE_SESSION_ID": session, "FORCE_HYPERLINK": "0"}, "files", "list")
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stdout)
	if !strings.Contains(result.Stdout, "reportsafetext") {
		t.Errorf("file name lost, got:\n%q", result.Stdout)
	}
}

// A function's log lines hold whatever it printed, page text included, and
// `--wait` streams them to stderr; its result is printed when the run ends.
func TestFunctionRunWaitTextOutputStripsTerminalEscapes(t *testing.T) {
	const function, run = "fn_terminal_escapes", "run_terminal_escapes"
	api := fakeAPI(t, "/functions/"+function+"/runs/"+run, `{"function_id":"`+function+`","function_run_id":"`+run+`","status":"closed",`+
		`"created_at":"2026-12-22T09:00:00Z","updated_at":"2026-12-22T09:00:05Z",`+
		`"logs":["visited `+terminalPayload+`","second line"],"result":"done `+terminalPayload+`"}`)
	result := runTextCLI(t, api.URL, map[string]string{"FORCE_HYPERLINK": "0"},
		"functions", "run-metadata", "--wait", "--function-id", function, "--run-id", run)
	requireSuccess(t, result)
	requireNoTerminalControl(t, result.Stderr)
	requireNoTerminalControl(t, result.Stdout)
	if !strings.Contains(result.Stderr, "visited safetext") || !strings.Contains(result.Stderr, "\ttabbed") || !strings.Contains(result.Stderr, "second line") {
		t.Errorf("log lines lost, got:\n%q", result.Stderr)
	}
	if !strings.Contains(result.Stdout, "done safetext") {
		t.Errorf("result lost, got:\n%q", result.Stdout)
	}
}

// `notte login` prints the API's link and code as status lines before it waits
// for approval. The stand-in API denies the login at the first poll, so the
// command ends without saving a key.
func TestLoginStatusTextOutputStripsTerminalEscapes(t *testing.T) {
	api := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/device/code":
			_, _ = w.Write([]byte(`{"device_code":"device-terminal-escapes","user_code":"HNVS-GHLG ` + terminalPayload + `",` +
				`"verification_uri":"https://console.notte.cc/oauth/device",` +
				`"verification_uri_complete":"https://console.notte.cc/oauth/device?user_code=` + terminalPayload + `",` +
				`"expires_in":60,"interval":1}`))
		case "/auth/device/token":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"access_denied"}`))
		default:
			http.NotFound(w, r)
		}
	})
	result := runTextCLI(t, api.URL, map[string]string{"NOTTE_API_KEY": "", "NOTTE_CONSOLE_URL": ""}, "login", "--no-browser")
	if result.ExitCode == 0 {
		t.Fatalf("login succeeded although the API denied it:\n%s\n%s", result.Stdout, result.Stderr)
	}
	requireNoTerminalControl(t, result.Stdout)
	requireNoTerminalControl(t, result.Stderr)
	if !strings.Contains(result.Stdout, "Visit https://console.notte.cc/oauth/device?user_code=safetext") ||
		!strings.Contains(result.Stdout, "shows the code HNVS-GHLG safetext") ||
		!strings.Contains(result.Stdout, "Waiting for approval") {
		t.Errorf("status lines lost, got:\n%q", result.Stdout)
	}
}

// A run's JSON result is parsed from the API's text: keys that differ only by
// a format character stay apart, and the characters are shown as \u escapes.
func TestFunctionRunJSONResultEscapesFormatCharacters(t *testing.T) {
	const function, run = "fn_terminal_escapes", "run_terminal_escapes"
	api := fakeAPI(t, "/functions/"+function+"/runs/"+run, `{"function_id":"`+function+`","function_run_id":"`+run+`","status":"closed",`+
		`"created_at":"2026-12-22T09:00:00Z","updated_at":"2026-12-22T09:00:05Z",`+
		`"result":"{\"ab\":1,\"a\u200bb\":2,\"file\":\"invoice\u202efdp.exe\"}"}`)
	result := runTextCLI(t, api.URL, map[string]string{"FORCE_HYPERLINK": "0"},
		"functions", "run-metadata", "--function-id", function, "--run-id", run)
	requireSuccess(t, result)
	requireNone(t, result.Stdout, []string{"\u200b", "\u202e"})
	for _, want := range []string{`"ab": 1`, `"a\u200bb": 2`, `"file": "invoice\u202efdp.exe"`} {
		if !strings.Contains(result.Stdout, want) {
			t.Errorf("missing %s in:\n%q", want, result.Stdout)
		}
	}
}
