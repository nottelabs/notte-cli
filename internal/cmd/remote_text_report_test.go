//go:build !js

package cmd

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/config"
	"github.com/nottelabs/notte-cli/internal/telemetry"
)

// remoteCanary stands for text the API, a page or a function wrote. Only
// words, so no scrubbing rule (paths, quotes, keys, numbers) can hide it.
const remoteCanary = "Quillon Jane Roe Elmwood Avenue"

// reportedEvent sends err as Execute does and returns the raw Sentry event.
func reportedEvent(t *testing.T, err error) string {
	t.Helper()
	var mu sync.Mutex
	var sent []string
	sentry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer sentry.Close()

	config.SetTestConfigDir(t.TempDir())
	t.Cleanup(func() { config.SetTestConfigDir("") })
	t.Setenv(telemetry.EnvTelemetry, "")
	t.Setenv("DO_NOT_TRACK", "")
	telemetry.Init("1.2.3", strings.Replace(sentry.URL, "http://", "http://public@", 1)+"/1")
	t.Cleanup(func() { telemetry.Init("dev", "") })

	code, _ := classifyError(err)
	telemetry.Report(telemetry.Failure{Err: err, Code: code, Output: "text"})
	telemetry.Flush()

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("sent %d events, want 1", len(sent))
	}
	return sent[0]
}

func apiResponse(status int, header http.Header, body string) error {
	if header == nil {
		header = http.Header{}
	}
	return HandleAPIResponse(&http.Response{StatusCode: status, Header: header}, []byte(body))
}

func failedScrape(message string) *api.DataSpace {
	success := false
	return &api.DataSpace{Structured: &api.StructuredDataBaseModel{Success: &success, Error: &message}}
}

// Text the API, a page or a function wrote can hold what a session saw while
// browsing. The user still reads it, but an error report names only the kind
// of failure: a fixed message the CLI writes, never the remote text.
func TestReportsNeverCarryRemoteText(t *testing.T) {
	hdr := func(k, v string) http.Header { h := http.Header{}; h.Set(k, v); return h }
	scrapeErr := func() error {
		_, err := extractScrapeStructuredData(failedScrape("extraction failed: data=" + remoteCanary))
		return err
	}
	cases := []struct {
		name string
		err  error
		want string // the exception value the report must send
	}{
		{"scrape structured error", scrapeErr(), "scrape failed"},
		{"scrape structured error, wrapped", fmt.Errorf("page scrape: %w", scrapeErr()), "scrape failed"},
		{"API error detail", apiResponse(500, nil, `{"detail":"`+remoteCanary+`"}`), "API error (500): Internal Server Error"},
		{"API error nested", apiResponse(422, nil, `{"error":{"code":"EXTRACTION_FAILED","message":"`+remoteCanary+`","source":"`+remoteCanary+`"}}`), "API error (422): EXTRACTION_FAILED"},
		{"API error raw body", apiResponse(502, nil, remoteCanary), "API error (502): Bad Gateway"},
		{"API error code with text", apiResponse(400, nil, `{"error":{"code":"`+remoteCanary+`","message":"x"}}`), "API error (400)"},
		{"auth error", apiResponse(401, nil, `{"detail":"`+remoteCanary+`"}`), "authentication error: invalid"},
		{"forbidden", apiResponse(403, nil, `{"detail":"`+remoteCanary+`"}`), "authentication error: forbidden"},
		{"plan limit", apiResponse(402, hdr("X-Error-Class", "NotteApiPlanLimitExceededError"), `{"detail":"`+remoteCanary+`"}`), "plan limit reached"},
		{"rate limit", apiResponse(429, nil, `{"detail":"`+remoteCanary+`"}`), "rate limit exceeded"},
		{"page action", executionFailureError(&api.SerializedError{ErrorType: "TimeoutError", DevMessage: remoteCanary}, nil, remoteCanary), "page action failed: TimeoutError"},
		{"page action, text as the error type", executionFailureError(&api.SerializedError{ErrorType: remoteCanary}, nil, ""), "page action failed"},
		{"page action, legacy exception", executionFailureError(nil, &[]string{remoteCanary}[0], remoteCanary+" again"), "page action failed"},
		{"tunnel check page", ipLookupPageError(remoteCanary), "the IP lookup page did not show an IP address"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(tc.err.Error(), remoteCanary) {
				t.Fatalf("the user no longer sees the remote text: %q", tc.err.Error())
			}
			event := reportedEvent(t, tc.err)
			for _, word := range strings.Fields(remoteCanary) {
				if len(word) > 3 && strings.Contains(event, word) {
					t.Errorf("event contains %q from the remote text: %s", word, event)
				}
			}
			if !strings.Contains(event, `"value":"`+tc.want+`"`) {
				t.Errorf("event does not send %q: %s", tc.want, event)
			}
		})
	}
}

// Both output modes return the same error for a failed instructed scrape.
func TestPrintScrapeResponseFailureIsRemote(t *testing.T) {
	for _, mode := range []string{"json", "text"} {
		t.Run(mode, func(t *testing.T) {
			orig := outputFormat
			outputFormat = mode
			t.Cleanup(func() { outputFormat = orig })
			err := PrintScrapeResponse(failedScrape(remoteCanary), true)
			if err == nil || !strings.Contains(err.Error(), remoteCanary) {
				t.Fatalf("err = %v, want the API's text for the user", err)
			}
			if event := reportedEvent(t, err); strings.Contains(event, "Elmwood") {
				t.Errorf("event contains the remote text: %s", event)
			}
		})
	}
}
