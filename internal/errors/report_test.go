package errors

import (
	stderrors "errors"
	"fmt"
	"strings"
	"testing"
)

type reportable interface{ ReportMessage() string }

func reportOf(t *testing.T, err error) string {
	t.Helper()
	var r reportable
	if !stderrors.As(err, &r) {
		t.Fatalf("%T is not reportable", err)
	}
	return r.ReportMessage()
}

// Only a code-shaped code reaches a report: one identifier, ASCII, short.
func TestReportCode(t *testing.T) {
	keep := []string{"INVALID_REQUEST", "invalid_grant", "session.not_found", "TimeoutError", "card-declined"}
	drop := []string{
		"", "Jane Roe", "data=Jane", "invalid\nJane", "élan", "ＩＮＶＡＬＩＤ", "INVALID\u0085x",
		"_leading", "1abc", strings.Repeat("A", 65), "code: Jane", "<script>",
	}
	for _, c := range keep {
		if got := ReportCode(c); got != c {
			t.Errorf("ReportCode(%q) = %q, want it kept", c, got)
		}
	}
	for _, c := range drop {
		if got := ReportCode(c); got != "" {
			t.Errorf("ReportCode(%q) = %q, want it dropped", c, got)
		}
	}
}

func TestAPIErrorReportsStatusAndCodeOnly(t *testing.T) {
	cases := []struct {
		err  *APIError
		want string
	}{
		{&APIError{StatusCode: 500, Code: "Internal Server Error", Message: "Jane Roe"}, "API error (500): Internal Server Error"},
		{&APIError{StatusCode: 422, Code: "EXTRACTION_FAILED", Message: "Jane Roe", Source: "Jane Roe"}, "API error (422): EXTRACTION_FAILED"},
		// A status text that does not match the status is someone's text.
		{&APIError{StatusCode: 400, Code: "Not Found", Message: "x"}, "API error (400)"},
		{&APIError{StatusCode: 400, Code: "Jane Roe owes 249.99", Message: "x"}, "API error (400)"},
	}
	for _, tc := range cases {
		if got := reportOf(t, tc.err); got != tc.want {
			t.Errorf("%+v reports %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestErrorsWithAPITextAreReportable(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&AuthError{Reason: "invalid", Message: "Jane Roe", Hint: "the access token in ~/Jane"}, "authentication error: invalid"},
		{&PlanLimitError{Message: "Jane Roe"}, "plan limit reached"},
		{&RateLimitError{Message: "Jane Roe"}, "rate limit exceeded"},
		{&RateLimitError{Message: "Jane Roe", Capacity: true}, "workspace is at capacity"},
		{Remote("scrape failed", "Jane Roe"), "scrape failed"},
		// However it is wrapped, the first reportable error in the chain decides.
		{fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", Remote("scrape failed", "Jane Roe"))), "scrape failed"},
		{stderrors.Join(stderrors.New("2 of 3 failed"), &APIError{StatusCode: 503, Code: "x y", Message: "Jane"}), "API error (503)"},
	}
	for _, tc := range cases {
		if got := reportOf(t, tc.err); got != tc.want {
			t.Errorf("%v reports %q, want %q", tc.err, got, tc.want)
		}
		if !strings.Contains(tc.err.Error(), "Jane Roe") && !strings.Contains(tc.err.Error(), "Jane") {
			t.Errorf("%T lost the text the user reads: %q", tc.err, tc.err.Error())
		}
	}
}

func TestRemoteWithoutText(t *testing.T) {
	if got := Remote("scrape failed", "").Error(); got != "scrape failed" {
		t.Errorf("Error() = %q", got)
	}
}
