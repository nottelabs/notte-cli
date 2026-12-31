package output

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// hostile holds what a sender could put in an email subject, an SMS or a page:
// clear the screen, set the title, write the clipboard (OSC 52), hide a link
// (OSC 8), an 8-bit CSI, a carriage return, a DEL and a bell.
const hostile = "safe\x1b[2J\x1b[Htext\x1b]0;pwned\x07\x1b]52;c;ZWNobw==\x1b\\" +
	"\x1b]8;;https://attacker.example/\x1b\\click\x1b]8;;\x1b\\\u009b31m\rover\x7f\x07\ttabbed"

const hostileStripped = "safetextclickover\ttabbed"

func requireClean(t *testing.T, out string) {
	t.Helper()
	for _, s := range []string{"\x1b", "\x07", "\r", "\x7f", "\u009b", "\u009d", "attacker.example", "ZWNobw==", "pwned"} {
		if strings.Contains(out, s) {
			t.Errorf("output contains %q:\n%q", s, out)
		}
	}
}

type state string

type inner struct {
	Note *string
	Tags []string
	Any  any
}

type outer struct {
	Name    string
	State   state
	When    time.Time
	Inner   inner
	Ptr     *inner
	Map     map[string]any
	Bytes   []byte
	Arr     [2]string
	private string
}

func TestSanitize_StripsEveryStringAndLeavesTheInputAlone(t *testing.T) {
	note := hostile
	when := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	in := &outer{
		Name: hostile, State: state(hostile), When: when,
		Inner: inner{Note: &note, Tags: []string{hostile}, Any: map[string]any{"k": []any{hostile}}},
		Ptr:   &inner{Note: &note},
		Map:   map[string]any{"plain": hostile},
		Bytes: []byte(hostile), Arr: [2]string{hostile, "x"}, private: hostile,
	}
	got := Sanitize(in)

	if got == in || got.Ptr == in.Ptr || got.Inner.Note == in.Inner.Note {
		t.Fatal("Sanitize returned the input's pointers instead of copies")
	}
	for _, s := range []string{
		got.Name, string(got.State), *got.Inner.Note, got.Inner.Tags[0], *got.Ptr.Note, got.Map["plain"].(string), got.Arr[0],
		got.Inner.Any.(map[string]any)["k"].([]any)[0].(string),
	} {
		if s != hostileStripped {
			t.Errorf("got %q, want %q", s, hostileStripped)
		}
	}
	if !got.When.Equal(when) || got.private != hostile || string(got.Bytes) != hostile || got.Arr[1] != "x" {
		t.Errorf("non-string data changed: %+v", got)
	}
	if in.Name != hostile || *in.Inner.Note != hostile || in.Map["plain"] != hostile || in.Inner.Tags[0] != hostile {
		t.Error("Sanitize changed its input")
	}
}

func TestSanitize_NilsAndInterfaces(t *testing.T) {
	var nilAny any
	if Sanitize(nilAny) != nil {
		t.Error("nil interface")
	}
	var nilPtr *outer
	if Sanitize(nilPtr) != nil {
		t.Error("nil pointer")
	}
	var v any = &[]string{hostile}
	if got := (*Sanitize(v).(*[]string))[0]; got != hostileStripped {
		t.Errorf("got %q", got)
	}
}

// A key with a control is escaped, and escaped again when that spelling is
// already another key, so no entry is lost and none prints a control.
func TestSanitize_MapKeys(t *testing.T) {
	got := Sanitize(map[string]string{
		"plain":       "1",
		"a\x1b[2Jb":   "2",
		`a\x1b[2Jb`:   "3",
		`back\slash`:  "4",
		"\u009b31m":   "5",
		"name\x1b]8;": "6",
		"a\u202eb":    "7",
		"a\u200bb":    "8",
	})
	if len(got) != 8 {
		t.Fatalf("entries lost: %q", got)
	}
	for k, v := range map[string]string{"plain": "1", `a\\x1b[2Jb`: "2", `a\x1b[2Jb`: "3", `back\slash`: "4", `\u009b31m`: "5", `name\x1b]8;`: "6", `a\u202eb`: "7", `a\u200bb`: "8"} {
		if got[k] != v {
			t.Errorf("%q = %q, want %q (all: %q)", k, got[k], v, got)
		}
	}
}

func TestTextFormatter_PrintStripsValuesAndKeys(t *testing.T) {
	var buf bytes.Buffer
	f := &TextFormatter{Writer: &buf, NoColor: true}
	type file struct {
		Name string
		Size int
	}
	if err := f.Print(map[string]any{
		"files":           []file{{Name: hostile, Size: 1}},
		"title\x1b]0;x\a": hostile,
		"list":            []string{hostile, "b"},
	}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	requireClean(t, out)
	for _, want := range []string{hostileStripped, `title\x1b]0;x\a`, hostileStripped + ", b"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	buf.Reset()
	if err := f.PrintTable([]string{"NAME"}, []map[string]any{{"NAME": hostile}}); err != nil {
		t.Fatal(err)
	}
	requireClean(t, buf.String())
}

// Error text quotes the page and the API (an action's exception).
func TestTextFormatter_PrintErrorStripsControls(t *testing.T) {
	f := &TextFormatter{Writer: io.Discard, NoColor: true}
	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	f.PrintError(errors.New("evaluation failed: " + hostile))
	_ = w.Close()
	os.Stderr = oldStderr
	var errBuf bytes.Buffer
	_, _ = io.Copy(&errBuf, r)
	requireClean(t, errBuf.String())
	if !strings.Contains(errBuf.String(), "evaluation failed: "+hostileStripped) {
		t.Errorf("got %q", errBuf.String())
	}
}

// A lone ESC or 8-bit control at the very end of a field is dropped too.
func TestSanitize_TrailingControls(t *testing.T) {
	for _, in := range []string{"code 204815\x1b", "code 204815\u009b", "code 204815\u009d", "code 204815\x1b]"} {
		if got := Sanitize(in); got != "code 204815" {
			t.Errorf("Sanitize(%q) = %q", in, got)
		}
	}
}
