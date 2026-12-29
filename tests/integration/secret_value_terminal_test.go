//go:build integration

package integration

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A function secret in an organization can be set by any of its admins and
// read by another, so its value is not always the reader's own. This test
// stores a value with terminal controls through the real API, then reads it
// back the two ways a person does: piped, where it must be the stored bytes,
// and on a terminal, where its controls must be shown escaped.

const secretControls = "safe\x1b]52;c;ZWNobyBwd25lZA==\x07\x1b[2J\u009b31m\rover\ttabbed"

// secretControlsEscaped is how the CLI shows secretControls on a terminal.
const secretControlsEscaped = `safe\x1b]52;c;ZWNobyBwd25lZA==\a\x1b[2J\u009b31m\rover\ttabbed`

// secretFormat holds only Unicode format characters that reorder or hide text
// (a right-to-left override, an isolate, a zero-width space, a byte order mark
// and a tag character), no C0 or C1 control.
const secretFormat = "invoice\u202efdp.exe \u2066admin\u2069 co\u200bde\ufeff\U000E0041"

const secretFormatEscaped = `invoice\u202efdp.exe \u2066admin\u2069 co\u200bde\ufeff\U000e0041`

func TestFunctionSecretsGetEscapesControlsOnATerminal(t *testing.T) {
	for name, tc := range map[string]struct{ value, escaped string }{
		"controls":          {secretControls, secretControlsEscaped},
		"format characters": {secretFormat, secretFormatEscaped},
	} {
		t.Run(name, func(t *testing.T) { testSecretOnATerminal(t, tc.value, tc.escaped) })
	}
}

func testSecretOnATerminal(t *testing.T, value, escaped string) {
	name := "INTEGRATION_SECRET_TTY_" + strings.NewReplacer("-", "_", ":", "_", ".", "_").Replace(time.Now().UTC().Format(time.RFC3339Nano))
	result := runCLI(t, "function", "secrets", "set", name, value)
	requireSuccess(t, result)
	id := jsonField(t, result.Stdout, "id")
	defer func() {
		if r := runCLI(t, "function", "secrets", "delete", id); r.ExitCode != 0 {
			t.Logf("Warning: failed to clean up function secret %s: %s", id, r.Stderr)
		}
	}()

	// Piped: the stored value, byte for byte.
	result = runCLIWithEnv(t, map[string]string{"NOTTE_NO_UPDATE_CHECK": "1"}, "-o", "text", "function", "secrets", "get", name)
	requireSuccess(t, result)
	if result.Stdout != value+"\n" {
		t.Errorf("piped stdout = %q, want the stored value %q", result.Stdout, value+"\n")
	}

	// On a terminal: escaped, and stderr (the same terminal) says so.
	out := runCLIInTerminal(t, "-o", "text", "function", "secrets", "get", name)
	// The terminal turns each newline into CR LF; any other CR came from us.
	out = strings.ReplaceAll(out, "\r\n", "\n")
	for _, c := range []string{"\x1b", "\x07", "\r", "\u009b", "\u202e", "\u2066", "\u200b", "\ufeff", "\U000E0041"} {
		if strings.Contains(out, c) {
			t.Errorf("terminal output contains %q:\n%q", c, out)
		}
	}
	if !strings.Contains(out, escaped+"\n") || !strings.Contains(out, "shown escaped") {
		t.Errorf("terminal output should be the escaped value and a warning:\n%q", out)
	}
}

func jsonField(t *testing.T, out, field string) string {
	t.Helper()
	var v map[string]any
	if err := parseJSON(out, &v); err != nil {
		t.Fatalf("parse %q: %v", out, err)
	}
	s, _ := v[field].(string)
	if s == "" {
		t.Fatalf("no %s in %q", field, out)
	}
	return s
}

// runCLIInTerminal runs the notte command with a pseudo-terminal as its
// stdout and stderr, through script(1), and returns what the terminal got.
func runCLIInTerminal(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	bin := buildCLI(t)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin", "freebsd":
		cmd = exec.CommandContext(ctx, "script", append([]string{"-q", "/dev/null", bin}, args...)...)
	default: // util-linux
		quoted := make([]string, 0, len(args)+1)
		for _, a := range append([]string{bin}, args...) {
			quoted = append(quoted, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
		}
		cmd = exec.CommandContext(ctx, "script", "-qfec", strings.Join(quoted, " "), "/dev/null")
	}
	cmd.Env = append(os.Environ(), "NOTTE_API_KEY="+os.Getenv("NOTTE_API_KEY"), "NOTTE_NO_UPDATE_CHECK=1", "NOTTE_CONFIG_DIR="+t.TempDir())
	if apiURL := os.Getenv("NOTTE_API_URL"); apiURL != "" {
		cmd.Env = append(cmd.Env, "NOTTE_API_URL="+apiURL)
	}
	cmd.Stdin = strings.NewReader("")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("script: %v\n%q", err, out.String())
	}
	return out.String()
}
