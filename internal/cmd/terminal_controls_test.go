package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

// Much of what text mode prints was written by someone other than the user: a
// persona's emails and texts come from whoever knows its address or number, a
// page's text and an evaluated value from the page, a file's name from the
// site it was downloaded from. None of it may pass an escape sequence to the
// terminal.

// hostileText clears the screen, sets the title, writes the clipboard (OSC
// 52), hides a link (OSC 8), and has an 8-bit CSI, a carriage return, a DEL
// and a bell, and Unicode format characters that reorder the text around them
// (bidi override, isolate, mark) or are invisible (zero-width space and
// joiner, byte order mark, a tag character).
const hostileText = "safe\x1b[2J\u202e\u2066\u200f\u200b\u200d\ufeff\U000E0041\x1b[Htext\x1b]0;pwned\x07\x1b]52;c;ZWNobw==\x1b\\" +
	"\x1b]8;;https://attacker.example/\x1b\\click\x1b]8;;\x1b\\\u009b31m\rover\x7f\x07\ttabbed"

const hostileTextStripped = "safetextclickover\ttabbed"

var hostileLeftovers = []string{
	"\x07", "\r", "\x7f", "\u009b", "\u009d", "attacker.example", "ZWNobw==", "pwned",
	"\u202e", "\u2066", "\u200f", "\u200b", "\u200d", "\ufeff", "\U000E0041",
}

func requireNoControls(t *testing.T, out string) {
	t.Helper()
	requireAbsent(t, out, append([]string{"\x1b"}, hostileLeftovers...))
}

func requireAbsent(t *testing.T, out string, forbidden []string) {
	t.Helper()
	for _, s := range forbidden {
		if strings.Contains(out, s) {
			t.Errorf("output contains %q:\n%q", s, out)
		}
	}
}

func jsonString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func textMode(t *testing.T) {
	t.Helper()
	testutil.SetupTestEnv(t)
	withFormat(t, "text")
	origNoColor := noColor
	noColor = true
	t.Cleanup(func() { noColor = origNoColor })
}

func TestRender_PersonaEmailsStripTerminalControls(t *testing.T) {
	textMode(t)
	// The attachment's name is shown as a link: that one link is the CLI's own
	// escape sequence, and the only one allowed.
	t.Setenv("FORCE_HYPERLINK", "1")
	subject, name, address, body, html := hostileText, hostileText, "a@example.com"+hostileText, hostileText+"\nline two", hostileText
	emails := []api.EmailResponse{
		{
			EmailId: "e-1", Subject: subject, SenderName: &name, SenderEmail: &address, TextContent: &body, CreatedAt: at(1),
			Attachments: &[]api.EmailAttachment{{Filename: "invoice" + hostileText + ".pdf", DownloadUrl: "https://files.example/1" + hostileText, SizeBytes: 10}},
		},
		{EmailId: "e-2", Subject: "html only", HtmlContent: &html, CreatedAt: at(1)},
	}
	stdout, _ := testutil.CaptureOutput(func() {
		if err := render(&emails); err != nil {
			t.Fatal(err)
		}
	})
	requireAbsent(t, stdout, hostileLeftovers)
	link := "\x1b]8;;https://files.example/1" + hostileTextStripped + "\x1b\\invoice" + hostileTextStripped + ".pdf\x1b]8;;\x1b\\"
	if !strings.Contains(stdout, link) || strings.Count(stdout, "\x1b") != 4 {
		t.Errorf("want exactly the attachment's own link %q in:\n%q", link, stdout)
	}
	for _, want := range []string{hostileTextStripped + "\n", hostileTextStripped + " <a@example.com" + hostileTextStripped + ">", "line two"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("missing %q in:\n%q", want, stdout)
		}
	}
	if emails[0].Subject != hostileText {
		t.Error("render changed the caller's value")
	}
}

func TestRender_PersonaSMSStripsTerminalControls(t *testing.T) {
	textMode(t)
	sender := "+1555" + hostileText
	messages := []api.SMSResponse{{SmsId: "sms-1", Sender: &sender, Body: hostileText, CreatedAt: at(0)}}
	stdout, _ := testutil.CaptureOutput(func() {
		if err := render(&messages); err != nil {
			t.Fatal(err)
		}
	})
	requireNoControls(t, stdout)
	if !strings.Contains(stdout, "safetextclickover tabbed") || !strings.Contains(stdout, "+1555safetext") {
		t.Errorf("message text missing:\n%q", stdout)
	}
}

func TestRender_FileNamesStripTerminalControls(t *testing.T) {
	textMode(t)
	t.Setenv("FORCE_HYPERLINK", "0")
	files := []sessionFile{{ID: "f-1", SessionID: "s-1", Filename: "report" + hostileText + ".pdf", MimeType: "application/pdf", Size: 1, CreatedAt: "2026-01-15T10:00:00Z"}}
	stdout, _ := testutil.CaptureOutput(func() {
		if err := render(files); err != nil {
			t.Fatal(err)
		}
	})
	requireNoControls(t, stdout)
	if !strings.Contains(stdout, "reportsafetextclickover") {
		t.Errorf("file name missing:\n%q", stdout)
	}
}

// A run's result is printed whole, as indented JSON when it is JSON. Decoding
// turns \u escapes back into controls, which must not reach the terminal
// either; JSON keeps them as escapes.
func TestRender_FunctionRunResultStripsTerminalControls(t *testing.T) {
	textMode(t)
	t.Setenv("FORCE_HYPERLINK", "0")
	for name, result := range map[string]string{
		"json":     `{"title":` + jsonString(t, hostileText) + `}`,
		"not json": hostileText,
	} {
		t.Run(name, func(t *testing.T) {
			result := result
			run := &api.GetFunctionRunResponse{FunctionId: "fn-1", FunctionRunId: "run-1", Status: api.GetFunctionRunResponseStatusClosed, Result: &result, CreatedAt: at(1), UpdatedAt: at(1)}
			stdout, _ := testutil.CaptureOutput(func() {
				if err := render(run); err != nil {
					t.Fatal(err)
				}
			})
			requireAbsent(t, stdout, []string{"\x1b", "\x07", "\r", "\x7f", "\u009b", "\u009d"})
			if !strings.Contains(stdout, "safe") || !strings.Contains(stdout, "tabbed") {
				t.Errorf("result missing:\n%q", stdout)
			}
		})
	}
}

// A JSON result holding raw format characters keeps every key and value: they
// are shown as \u escapes, so keys that differ only by one stay apart.
func TestRender_FunctionRunJSONResultEscapesFormatCharacters(t *testing.T) {
	textMode(t)
	t.Setenv("FORCE_HYPERLINK", "0")
	result := "{\"ab\":1,\"a\u200bb\":2,\"file\":\"invoice\u202efdp.exe\"}"
	run := &api.GetFunctionRunResponse{FunctionId: "fn-1", FunctionRunId: "run-1", Status: api.GetFunctionRunResponseStatusClosed, Result: &result, CreatedAt: at(1), UpdatedAt: at(1)}
	stdout, _ := testutil.CaptureOutput(func() {
		if err := render(run); err != nil {
			t.Fatal(err)
		}
	})
	requireAbsent(t, stdout, []string{"\u200b", "\u202e"})
	for _, want := range []string{`"ab": 1`, `"a\u200bb": 2`, `"file": "invoice\u202efdp.exe"`} {
		if !strings.Contains(stdout, want) {
			t.Errorf("missing %s in:\n%q", want, stdout)
		}
	}
}

// A response without a designed view falls back to the generic formatter.
func TestRender_GenericFallbackStripsTerminalControls(t *testing.T) {
	textMode(t)
	stdout, _ := testutil.CaptureOutput(func() {
		if err := render(map[string]any{"name\x1b]0;x\a": hostileText, "nested": map[string]any{"v": []any{hostileText}}}); err != nil {
			t.Fatal(err)
		}
	})
	requireNoControls(t, stdout)
	if !strings.Contains(stdout, `name\x1b]0;x\a`) || !strings.Contains(stdout, hostileTextStripped) {
		t.Errorf("value or escaped key missing:\n%q", stdout)
	}
}

func TestPageEvalJs_StripsTerminalControls(t *testing.T) {
	server := setupPageTest(t)
	withFormat(t, "text")
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200,
		`{"action":{"type":"evaluate_js"},"data":{"markdown":`+jsonString(t, hostileText)+`},"message":`+jsonString(t, "Evaluated "+hostileText)+
			`,"session":{"session_id":"`+pageSessionIDTest+`","status":"ACTIVE"},"success":true}`)
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	stdout, stderr := testutil.CaptureOutput(func() {
		if err := runPageEvalJs(cmd, []string{"document.title"}); err != nil {
			t.Fatal(err)
		}
	})
	requireNoControls(t, stdout)
	requireNoControls(t, stderr)
	if stdout != hostileTextStripped+"\n" || !strings.Contains(stderr, "Evaluated "+hostileTextStripped) {
		t.Errorf("stdout=%q stderr=%q", stdout, stderr)
	}
}

// JSON output is the API's value, escapes and all, byte for byte.
func TestPageEvalJs_JSONKeepsTheValue(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200,
		`{"action":{"type":"evaluate_js"},"data":{"markdown":`+jsonString(t, hostileText)+`},"message":"ok","session":{"session_id":"`+pageSessionIDTest+`","status":"ACTIVE"},"success":true}`)
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	stdout, _ := testutil.CaptureOutput(func() {
		if err := runPageEvalJs(cmd, []string{"document.title"}); err != nil {
			t.Fatal(err)
		}
	})
	var got struct {
		Data struct {
			Markdown string `json:"markdown"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got.Data.Markdown != hostileText {
		t.Errorf("JSON output changed the value: %v\n%q", err, stdout)
	}
}

func TestPageAction_MessageStripsTerminalControls(t *testing.T) {
	server := setupPageTest(t)
	withFormat(t, "text")
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200,
		`{"action":{"type":"click"},"data":{},"message":`+jsonString(t, "Clicked "+hostileText)+`,"session":{"session_id":"`+pageSessionIDTest+`","status":"ACTIVE"},"success":true}`)
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	stdout, _ := testutil.CaptureOutput(func() {
		if err := runPageClick(cmd, []string{"#submit"}); err != nil {
			t.Fatal(err)
		}
	})
	requireNoControls(t, stdout)
	if !strings.Contains(stdout, "Clicked "+hostileTextStripped) {
		t.Errorf("message missing:\n%q", stdout)
	}
}

// A function's log lines hold whatever it printed, page text included.
func TestFunctionRunWait_LogLinesStripTerminalControls(t *testing.T) {
	setupFunctionRunTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"function_id":"fn_123","function_run_id":"run_123","status":"closed","logs":[` + jsonString(t, "log "+hostileText) + `],"result":"{}"}`))
	}))
	defer server.Close()
	client, err := api.NewClientWithURL("test-key", server.URL, "test")
	if err != nil {
		t.Fatal(err)
	}
	_, stderr := testutil.CaptureOutput(func() {
		if err := waitFunction(context.Background(), client, functionIDTest, functionRunIDTest, false, time.Millisecond); err != nil {
			t.Fatal(err)
		}
	})
	requireNoControls(t, stderr)
	if !strings.Contains(stderr, "log "+hostileTextStripped) {
		t.Errorf("log line missing:\n%q", stderr)
	}
}

func TestSessionStatus_StripsTerminalControls(t *testing.T) {
	textMode(t)
	t.Setenv("FORCE_HYPERLINK", "0")
	reason := "page crashed: " + hostileText
	resp := &api.SessionResponse{SessionId: "s-1", Status: api.SessionResponseStatusClosed, Error: &reason, CreatedAt: at(1), LastAccessedAt: at(1)}
	stdout, _ := testutil.CaptureOutput(func() {
		if err := printSessionStatus(resp); err != nil {
			t.Fatal(err)
		}
	})
	requireNoControls(t, stdout)
	if !strings.Contains(stdout, "page crashed: "+hostileTextStripped) {
		t.Errorf("error missing:\n%q", stdout)
	}
}

// The forms a sender could try next: 8-bit (C1) controls, every string
// terminator, a lone ESC, and escapes nested in a link's label. Each goes in
// an email's subject, sender, body and attachment name; the only escape
// sequence left is the CLI's own link to the attachment.
func TestRender_EmailEscapeVariants(t *testing.T) {
	variants := map[string]string{
		"C1 CSI":                    "\u009b2J\u009b31m",
		"C1 OSC ended by C1 ST":     "\u009d52;c;ZWNobw==\u009c",
		"C1 OSC ended by BEL":       "\u009d0;pwned\a",
		"OSC ended by ESC ST":       "\x1b]0;pwned\x1b\\",
		"OSC ended by BEL":          "\x1b]52;c;ZWNobw==\a",
		"OSC ended by C1 ST":        "\x1b]8;;https://attacker.example/\u009c",
		"unterminated OSC":          "\x1b]8;;https://attacker.example/",
		"DCS and APC":               "\x1bPq#0\x1b\\\x1b_pwned\x1b\\\u0090q\u009c",
		"bare ESC before a newline": "\x1b\n",
		"bare ESC then a letter":    "\x1bc",
		"charset selection":         "\x1b(0",
		"link with escapes in its label": "\x1b]8;;https://attacker.example/\x1b\\" +
			"\x1b[1m\u009b4mclick\x1b]0;pwned\a\x1b]8;;\x1b\\",
		"C1 controls alone": "\u0085\u008d\u009a",
		"DEL, BEL, CR":      "\x7f\a\r",
	}
	for name, variant := range variants {
		t.Run(name, func(t *testing.T) {
			textMode(t)
			t.Setenv("FORCE_HYPERLINK", "1")
			field := "before" + variant + "after"
			address := "a@example.com"
			emails := []api.EmailResponse{{
				EmailId: "e-1", Subject: field, SenderName: &field, SenderEmail: &address, TextContent: &field, CreatedAt: at(1),
				Attachments: &[]api.EmailAttachment{{Filename: field + ".pdf", DownloadUrl: "https://files.example/1", SizeBytes: 10}},
			}}
			stdout, _ := testutil.CaptureOutput(func() {
				if err := render(&emails); err != nil {
					t.Fatal(err)
				}
			})
			ownLink := regexp.MustCompile("\x1b\\]8;;https://files\\.example/1\x1b\\\\[^\x1b]*\x1b\\]8;;\x1b\\\\")
			rest := ownLink.ReplaceAllString(stdout, "")
			if strings.Count(stdout, "\x1b]8;;") != 2 || strings.ContainsAny(rest, "\x1b\a\r\x7f") || strings.ContainsFunc(rest, func(r rune) bool { return r >= 0x80 && r <= 0x9f }) {
				t.Errorf("controls left besides the attachment's own link:\n%q", stdout)
			}
			// An OSC with no terminator loses only its introducer, so what
			// follows stays on screen as plain text, as in errors since #297.
			if name != "unterminated OSC" {
				requireAbsent(t, stdout, []string{"attacker.example", "ZWNobw==", "pwned"})
			}
			if strings.Count(stdout, "before") != 4 || strings.Count(stdout, "after") != 4 {
				t.Errorf("visible text lost:\n%q", stdout)
			}
		})
	}
}

// Status lines quote the API too: a login code and link, an error, an address.
func TestPrintInfoAndResult_StripTerminalControls(t *testing.T) {
	textMode(t)
	stdout, _ := testutil.CaptureOutput(func() {
		PrintInfo("Visit https://console.example/device and check the code " + hostileText)
		if err := PrintResult("Tunnel works: left from "+hostileText, map[string]any{"exit": hostileText}); err != nil {
			t.Fatal(err)
		}
	})
	requireNoControls(t, stdout)
	if strings.Count(stdout, hostileTextStripped) != 2 {
		t.Errorf("message text lost:\n%q", stdout)
	}

	withFormat(t, "json")
	stdout, _ = testutil.CaptureOutput(func() {
		if err := PrintResult("left from "+hostileText, map[string]any{"exit": hostileText}); err != nil {
			t.Fatal(err)
		}
	})
	var got map[string]string
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got["exit"] != hostileText || got["message"] != "left from "+hostileText {
		t.Errorf("JSON output changed the data: %v\n%q", err, stdout)
	}
}
