//go:build integration

package integration

import (
	"encoding/json"
	"strings"
	"testing"
)

// The extractor's error of a failed instructed scrape can quote the page or
// the data it read. The user still reads it; the error report says only that
// the scrape failed, in both output modes.
func TestTelemetryFailedScrapeOmitsTheExtractorsError(t *testing.T) {
	const session = "sess_telemetry_scrape"
	const private = "Quillon Jane Roe Elmwood Avenue"
	api := fakeAPI(t, "/sessions/"+session+"/page/scrape",
		`{"markdown":"","structured":{"success":false,"error":"Extraction failed: data=`+private+`"}}`)

	for _, mode := range []string{"json", "text"} {
		t.Run(mode, func(t *testing.T) {
			sentry := newFakeSentry(t)
			bin := buildRelease(t, sentry.dsn())
			result, _ := runBinary(t, bin, map[string]string{
				"NOTTE_API_URL":    api.URL,
				"NOTTE_API_KEY":    "sk-notte-telemetry-scrape-test",
				"NOTTE_SESSION_ID": session,
			}, "-o", mode, "page", "scrape", "--instructions", "get the address")
			requireFailure(t, result)
			if !strings.Contains(result.Stderr, private) {
				t.Fatalf("stderr lost the extractor's error: %s", result.Stderr)
			}
			events, raw := sentry.events(t)
			if len(events) != 1 {
				t.Fatalf("received %d events, want 1", len(events))
			}
			if e := events[0]; e.Tags["command"] != "page scrape" || len(e.Exception) == 0 || e.Exception[0].Value != "scrape failed" {
				t.Fatalf("unexpected event: tags %v exception %+v", e.Tags, e.Exception)
			}
			for _, word := range strings.Fields(private) {
				if strings.Contains(raw, word) {
					t.Errorf("the report contains %q", word)
				}
			}
		})
	}
}

// An API error is reported by its status and code; the API's message, which
// the user still reads, stays out of the report.
func TestTelemetryAPIErrorOmitsTheAPIsMessage(t *testing.T) {
	sentry := newFakeSentry(t)
	bin := buildRelease(t, sentry.dsn())
	const missing = "7f3c2b1a-0d9e-4c8b-a7f6-e5d4c3b2a190"
	result, _ := runBinary(t, bin, nil, "-o", "json", "sessions", "status", "--session-id", missing)
	if result.ExitCode != 4 {
		t.Fatalf("exit code %d, want 4 (not found)\nstderr: %s", result.ExitCode, result.Stderr)
	}
	var printed struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(result.Stderr), &printed); err != nil {
		t.Fatalf("stderr is not a JSON error: %s (%v)", result.Stderr, err)
	}
	// The JSON error is the API's message ("Session <id> not found. ...").
	message := strings.ReplaceAll(printed.Error, missing, "")
	if !strings.Contains(printed.Error, missing) {
		t.Fatalf("the user does not see the API's message: %q", printed.Error)
	}

	events, raw := sentry.events(t)
	if len(events) != 1 {
		t.Fatalf("received %d events, want 1", len(events))
	}
	value := events[0].Exception[0].Value
	if !strings.HasPrefix(value, "API error (404)") || strings.Contains(value, " - ") {
		t.Errorf("report value %q, want the status and code only", value)
	}
	for _, word := range strings.Fields(message) {
		if len(word) > 3 && strings.Contains(value, strings.Trim(word, ".,")) {
			t.Errorf("report value %q contains %q from the API's message", value, word)
		}
	}
	if strings.Contains(raw, missing) {
		t.Error("the report contains the session ID")
	}
}
