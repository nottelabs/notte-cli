package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
// and a bell.
const hostileText = "safe\x1b[2J\x1b[Htext\x1b]0;pwned\x07\x1b]52;c;ZWNobw==\x1b\\" +
	"\x1b]8;;https://attacker.example/\x1b\\click\x1b]8;;\x1b\\\u009b31m\rover\x7f\x07\ttabbed"

const hostileTextStripped = "safetextclickover\ttabbed"

var hostileLeftovers = []string{"\x07", "\r", "\x7f", "\u009b", "\u009d", "attacker.example", "ZWNobw==", "pwned"}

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
