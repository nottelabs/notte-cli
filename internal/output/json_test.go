package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// JSON output is the API's data, but it may still be printed to a terminal.
// encoding/json escapes C0 controls and leaves DEL and the C1 controls raw;
// the formatter escapes those too, and the JSON still decodes to the same
// value.
func TestJSONFormatterEscapesEveryControl(t *testing.T) {
	value := map[string]any{
		"value": "a\x1b]52;c;eA==\x07b\u009b2Jc\u009d0;t\u009cd\x7fe\re",
		"keys":  map[string]string{"k\u009b": "v"},
	}
	var buf bytes.Buffer
	if err := (&JSONFormatter{Writer: &buf}).Print(value); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, r := range out[:len(out)-1] {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			t.Errorf("output holds control %U: %q", r, out)
		}
	}
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %v: %q", err, out)
	}
	if got["value"] != value["value"] || got["keys"].(map[string]any)["k\u009b"] != "v" {
		t.Errorf("decoded %#v, want %#v", got, value)
	}
}

// Without those controls the output is what encoding/json writes.
func TestJSONFormatterUnchangedWithoutControls(t *testing.T) {
	value := map[string]any{"a": "plain é 鍵 <tag> & \"q\" \\", "n": 1.5, "line": "x\ny\tz"}
	var want, got bytes.Buffer
	_ = json.NewEncoder(&want).Encode(value)
	if err := (&JSONFormatter{Writer: &got}).Print(value); err != nil {
		t.Fatal(err)
	}
	if got.String() != want.String() {
		t.Errorf("got %q, want %q", got.String(), want.String())
	}
}

func TestEscapeJSONControls(t *testing.T) {
	for in, want := range map[string]string{
		`"a"`:            `"a"`,
		"\"a\u009bb\"":   `"a\u009bb"`,
		"\"\x7f\u0085\"": `"\u007f\u0085"`,
	} {
		if got := EscapeJSONControls(in); got != want {
			t.Errorf("EscapeJSONControls(%q) = %q, want %q", in, got, want)
		}
		if strings.ContainsAny(EscapeJSONControls(in), "\x7f\u0085\u009b") {
			t.Errorf("control left in %q", EscapeJSONControls(in))
		}
	}
}
