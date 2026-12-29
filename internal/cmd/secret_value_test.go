package cmd

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

// A function secret in an organization can be written by any of its admins
// and read by another, so its value is text someone else may control. It is
// printed raw when piped (that is what it is for), and with its controls
// visibly escaped when it would reach a terminal.

func withStdoutTerminal(t *testing.T, terminal bool) {
	t.Helper()
	orig := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return terminal }
	t.Cleanup(func() { writerIsTerminal = orig })
}

func secretsGet(t *testing.T, value string) (stdout, stderr string) {
	t.Helper()
	server := setupFunctionTest(t)
	server.AddResponse("/secrets/API_KEY", 200, `{"value":`+jsonString(t, value)+`}`)
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	return testutil.CaptureOutput(func() {
		if err := runFunctionSecretsGet(cmd, []string{"API_KEY"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

// A value whose only hidden characters are format characters (no C0 or C1
// control) is escaped on a terminal too.
func TestFunctionSecretsGet_TerminalEscapesFormatCharacters(t *testing.T) {
	withFormat(t, "text")
	withStdoutTerminal(t, true)
	stdout, stderr := secretsGet(t, "invoice\u202efdp.exe \u2066admin\u2069 co\u200bde\ufeff\U000E0041")
	if want := `invoice\u202efdp.exe \u2066admin\u2069 co\u200bde\ufeff\U000e0041` + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if !strings.Contains(stderr, "escaped") {
		t.Errorf("stderr should say the value is escaped: %q", stderr)
	}
}

func TestFunctionSecretsGet_TerminalEscapesControls(t *testing.T) {
	withFormat(t, "text")
	withStdoutTerminal(t, true)
	stdout, stderr := secretsGet(t, hostileText)
	// The escaped form keeps every byte as visible text, so the value can still
	// be read off, but no control character reaches the terminal.
	controls := []string{"\x1b", "\x07", "\r", "\x7f", "\u009b", "\u009d", "\u202e", "\u200b", "\ufeff", "\U000E0041"}
	requireAbsent(t, stdout, controls)
	requireAbsent(t, stderr, controls)
	want := `safe\x1b[2J\u202e\u2066\u200f\u200b\u200d\ufeff\U000e0041\x1b[Htext\x1b]0;pwned\a\x1b]52;c;ZWNobw==\x1b\\` +
		`\x1b]8;;https://attacker.example/\x1b\\click\x1b]8;;\x1b\\\u009b31m\rover\x7f\a\ttabbed` + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if !strings.Contains(stderr, "escaped") || !strings.Contains(stderr, "-o json") {
		t.Errorf("stderr should say the value is escaped and how to get it raw: %q", stderr)
	}
}

// The variants a terminal acts on: 8-bit C1 controls alone, a bare CR that
// overwrites the line, a lone ESC, BEL and DEL, and a control after a newline.
func TestFunctionSecretsGet_TerminalEscapesEveryControlForm(t *testing.T) {
	withFormat(t, "text")
	withStdoutTerminal(t, true)
	for name, tc := range map[string]struct{ value, want string }{
		"c1 csi":               {"a\u009b2Jb", `a\u009b2Jb`},
		"c1 osc":               {"a\u009d52;c;eA==\u009cb", `a\u009d52;c;eA==\u009cb`},
		"carriage":             {"hunter2\rfake", `hunter2\rfake`},
		"lone escape":          {"a\x1b", `a\x1b`},
		"bell":                 {"a\x07", `a\a`},
		"del":                  {"a\x7f", `a\x7f`},
		"newline with control": {"line1\nline2\x1b[2J", `line1\nline2\x1b[2J`},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr := secretsGet(t, tc.value)
			requireAbsent(t, stdout, []string{"\x1b", "\x07", "\r", "\x7f", "\u009b", "\u009c", "\u009d"})
			if stdout != tc.want+"\n" {
				t.Errorf("stdout = %q, want %q", stdout, tc.want+"\n")
			}
			if !strings.Contains(stderr, "escaped") {
				t.Errorf("no warning on stderr: %q", stderr)
			}
		})
	}
}

// A value without controls prints exactly as stored, even on a terminal:
// newlines and tabs (a PEM key), quotes, backslashes and non-ASCII text.
func TestFunctionSecretsGet_TerminalKeepsPlainValue(t *testing.T) {
	withFormat(t, "text")
	withStdoutTerminal(t, true)
	value := "-----BEGIN KEY-----\nab\tc\"d\\e é 鍵\n-----END KEY-----"
	stdout, stderr := secretsGet(t, value)
	if stdout != value+"\n" {
		t.Errorf("stdout = %q, want %q", stdout, value+"\n")
	}
	if stderr != "" {
		t.Errorf("unexpected stderr: %q", stderr)
	}
}

// Piped or redirected, the value is the stored bytes, as before.
func TestFunctionSecretsGet_PipedKeepsRawValue(t *testing.T) {
	withFormat(t, "text")
	withStdoutTerminal(t, false)
	stdout, stderr := secretsGet(t, hostileText)
	if stdout != hostileText+"\n" {
		t.Errorf("stdout = %q, want the raw value", stdout)
	}
	if stderr != "" {
		t.Errorf("unexpected stderr: %q", stderr)
	}
}

// JSON output is the value itself; its encoder escapes the controls.
func TestFunctionSecretsGet_JSONKeepsValue(t *testing.T) {
	withFormat(t, "json")
	withStdoutTerminal(t, true)
	stdout, _ := secretsGet(t, hostileText)
	var got api.SecretValueResponse
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	if got.Value != hostileText {
		t.Errorf("value = %q, want %q", got.Value, hostileText)
	}
	if strings.Contains(stdout, "\x1b") {
		t.Errorf("JSON output holds a raw ESC: %q", stdout)
	}
}

// The real check: a pipe and a file are not terminals.
func TestWriterIsTerminal_PipeAndFile(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	if writerIsTerminal(w) {
		t.Error("a pipe counts as a terminal")
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if writerIsTerminal(f) {
		t.Error("a file counts as a terminal")
	}
	if writerIsTerminal(&strings.Builder{}) {
		t.Error("a non-file writer counts as a terminal")
	}
}
