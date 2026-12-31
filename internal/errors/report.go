package errors

import (
	"fmt"
	"net/http"
	"regexp"
)

// An error report (internal/telemetry) sends the ReportMessage of the first
// error in the chain that has one instead of the error's text. Every error
// that holds text the API, a page or a function wrote has one: that text can
// hold what a session saw while browsing (names, amounts, extracted data). The
// user still reads the whole text; a report names only the kind of failure,
// in words the CLI writes.

// RemoteError is a failure whose text someone else wrote, such as the error
// of a failed instructed scrape. Error is that text, for the user; a report
// sends only Kind.
type RemoteError struct {
	// Kind is the CLI's fixed name for the failure: "scrape failed".
	Kind string
	// Text is what the user reads: the remote text, with the CLI's context.
	Text string
}

// Remote is a failure of the given kind whose text another party wrote.
func Remote(kind, text string) error {
	return &RemoteError{Kind: kind, Text: text}
}

func (e *RemoteError) Error() string {
	if e.Text == "" {
		return e.Kind
	}
	return e.Text
}

func (e *RemoteError) ReportMessage() string { return e.Kind }

// codeShape is an error code as APIs write them: one identifier
// (INVALID_REQUEST, invalid_grant, session.not_found), never a sentence.
var codeShape = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)

// ReportCode is code when it has the shape of an error code, else "". A
// code the API sends is still its text: one that looks like anything else is
// left out of a report.
func ReportCode(code string) string {
	if codeShape.MatchString(code) {
		return code
	}
	return ""
}

// ReportCode is the error code a report may name: the API's code when it has
// the shape of one, or the status text the CLI filled in.
func (e *APIError) ReportCode() string {
	if e.Code != "" && e.Code == http.StatusText(e.StatusCode) {
		return e.Code
	}
	return ReportCode(e.Code)
}

// ReportMessage names the status and code, never the API's message or source.
func (e *APIError) ReportMessage() string {
	msg := fmt.Sprintf("API error (%d)", e.StatusCode)
	if code := e.ReportCode(); code != "" {
		msg += ": " + code
	}
	return msg
}

// ReportMessage names the reason, never the API's message or the CLI's hint,
// which can name the key file.
func (e *AuthError) ReportMessage() string {
	if reason := ReportCode(e.Reason); reason != "" {
		return "authentication error: " + reason
	}
	return "authentication error"
}

func (e *PlanLimitError) ReportMessage() string { return "plan limit reached" }

func (e *RateLimitError) ReportMessage() string {
	if e.Capacity {
		return "workspace is at capacity"
	}
	return "rate limit exceeded"
}
