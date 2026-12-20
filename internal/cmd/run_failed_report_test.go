//go:build !js

package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nottelabs/notte-cli/internal/config"
	"github.com/nottelabs/notte-cli/internal/telemetry"
)

// The event an error report sends for a failed run holds neither the
// function's error code and message nor the run ID.
func TestRunFailedReportEventOmitsTheFunctionsError(t *testing.T) {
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

	err := &runFailedError{runID: "run_8f3a", rejected: true, code: "card_declined", reason: "card of Jane Doe ending 4242 was declined"}
	code, _ := classifyError(err)
	telemetry.Report(telemetry.Failure{Err: err, Code: code, Output: "text"})
	telemetry.Flush()

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("sent %d events, want 1", len(sent))
	}
	if !strings.Contains(sent[0], "function run rejected") {
		t.Fatalf("event does not say the run was rejected: %s", sent[0])
	}
	for _, secret := range []string{"Jane", "4242", "card_declined", "run_8f3a"} {
		if strings.Contains(sent[0], secret) {
			t.Errorf("event contains %q: %s", secret, sent[0])
		}
	}
}
