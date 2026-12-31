package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf16"

	apierrors "github.com/nottelabs/notte-cli/internal/errors"
)

// JSONFormatter outputs data as JSON
type JSONFormatter struct {
	Writer io.Writer
	// ErrorCode, when set, is added to printed errors as "code": a stable name
	// for the kind of failure ("unauthorized", "not_found", "usage", ...).
	ErrorCode string
}

func (f *JSONFormatter) Print(data any) error {
	return encodeJSON(f.Writer, data)
}

// encodeJSON writes data as one line of JSON. encoding/json escapes C0
// controls but writes DEL and the C1 controls (such as the 8-bit CSI, U+009B)
// as they are, and a terminal can act on those. They can only occur inside
// strings, so EscapeJSONControls gives them a \u escape: the JSON decodes to
// the same value, and nothing in it reaches the terminal as a control.
func encodeJSON(w io.Writer, data any) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(data); err != nil {
		return err
	}
	_, err := io.WriteString(w, EscapeJSONControls(buf.String()))
	return err
}

// EscapeJSONControls returns JSON text with DEL and the C1 controls, which
// encoding/json leaves as they are, written as \u escapes.
func EscapeJSONControls(s string) string {
	if !strings.ContainsFunc(s, isUnescapedJSONControl) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 16)
	for _, r := range s {
		if isUnescapedJSONControl(r) {
			fmt.Fprintf(&sb, `\u%04x`, r)
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func isUnescapedJSONControl(r rune) bool {
	return r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

// DisplayJSON returns JSON text that text mode shows on a terminal, with every
// character a terminal would not show as it is (DEL, the C1 controls and the
// Unicode format characters such as bidirectional overrides and zero-width
// spaces, see errors.StripTerminalControls) written as a \u escape. It decodes
// to the same value. JSON output keeps the format characters as they are
// (EscapeJSONControls): scripts read it, not a person.
func DisplayJSON(s string) string {
	hidden := func(r rune) bool { return r != '\n' && r != '\t' && r >= 0x20 && !apierrors.IsDisplayed(r) }
	if !strings.ContainsFunc(s, hidden) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 16)
	for _, r := range s {
		if !hidden(r) {
			sb.WriteRune(r)
			continue
		}
		if r > 0xffff {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&sb, `\u%04x\u%04x`, hi, lo)
			continue
		}
		fmt.Fprintf(&sb, `\u%04x`, r)
	}
	return sb.String()
}

func (f *JSONFormatter) PrintError(err error) {
	// For API errors, include status code and message
	if apiErr, ok := err.(*apierrors.APIError); ok && apiErr.Message != "" {
		errObj := map[string]any{
			"error":       apiErr.Message,
			"status_code": apiErr.StatusCode,
		}
		if f.ErrorCode != "" {
			errObj["code"] = f.ErrorCode
		}
		if encErr := encodeJSON(os.Stderr, errObj); encErr != nil {
			fmt.Fprintf(os.Stderr, "Error %d: %s\n", apiErr.StatusCode, StripControls(apiErr.Message))
		}
		return
	}

	// For auth errors, include status code, reason, and message
	if authErr, ok := err.(*apierrors.AuthError); ok {
		errObj := map[string]any{
			"error":       authErr.Reason,
			"status_code": authErr.StatusCode,
		}
		if authErr.Message != "" {
			errObj["message"] = authErr.Message
		}
		if authErr.Hint != "" {
			errObj["hint"] = authErr.Hint
		}
		if f.ErrorCode != "" {
			errObj["code"] = f.ErrorCode
		}
		if encErr := encodeJSON(os.Stderr, errObj); encErr != nil {
			fmt.Fprintf(os.Stderr, "Error %d: %s\n", authErr.StatusCode, StripControls(err.Error()))
		}
		return
	}

	errObj := map[string]string{"error": err.Error()}
	if f.ErrorCode != "" {
		errObj["code"] = f.ErrorCode
	}
	if encErr := encodeJSON(os.Stderr, errObj); encErr != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", StripControls(err.Error()))
	}
}
