//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// requireReportOmits checks the one report a failed command sent: it says
// want and holds none of the words of private.
func requireReportOmits(t *testing.T, sentry *fakeSentry, command, want, private string) {
	t.Helper()
	events, raw := sentry.events(t)
	if len(events) != 1 {
		t.Fatalf("received %d events, want 1", len(events))
	}
	if e := events[0]; e.Tags["command"] != command || len(e.Exception) == 0 || e.Exception[0].Value != want {
		t.Fatalf("unexpected event: tags %v exception %+v, want %q", e.Tags, e.Exception, want)
	}
	for _, word := range strings.Fields(private) {
		if strings.Contains(raw, word) {
			t.Errorf("the report contains %q", word)
		}
	}
}

// jsonHandler answers each path with its JSON body and status.
func jsonHandler(routes map[string]struct {
	status int
	body   string
}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		route, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(route.status)
		_, _ = w.Write([]byte(route.body))
	}
}

type route = struct {
	status int
	body   string
}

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

// The login server's OAuth error description is shown to the user; the report
// names only the OAuth error code, whether the login fails to start or while
// it waits for approval.
func TestTelemetryLoginErrorOmitsTheDescription(t *testing.T) {
	const private = "Quillon Jane Roe Elmwood Avenue"
	oauthErr := `{"error":"invalid_client","error_description":"` + private + `"}`
	code := `{"device_code":"dev","user_code":"ABCD-EFGH","verification_uri":"https://console.example.invalid/device","expires_in":60,"interval":1}`
	cases := map[string]map[string]route{
		"start": {"/auth/device/code": {http.StatusBadRequest, oauthErr}},
		"poll": {
			"/auth/device/code":  {http.StatusOK, code},
			"/auth/device/token": {http.StatusBadRequest, oauthErr},
		},
	}
	for name, routes := range cases {
		t.Run(name, func(t *testing.T) {
			api := newRecorder(t, jsonHandler(routes))
			sentry := newFakeSentry(t)
			bin := buildRelease(t, sentry.dsn())
			result, _ := runBinary(t, bin, map[string]string{"NOTTE_API_URL": api.URL, "NOTTE_API_KEY": ""},
				"login", "--no-browser")
			requireFailure(t, result)
			if !strings.Contains(result.Stderr, private) {
				t.Fatalf("stderr lost the server's description: %s", result.Stderr)
			}
			requireReportOmits(t, sentry, "login", "login failed: invalid_client", private)
		})
	}
}

// A payment that ends with an error code, or a status the CLI does not know,
// is reported without the API's code or status text.
func TestTelemetryPaymentWaitOmitsTheAPIsText(t *testing.T) {
	const id = "0b7e9a52-3c1d-4f6e-8a9b-2d4c6e8f0a1b"
	const private = "Quillon Jane Roe Elmwood Avenue"
	cases := []struct {
		name, payment, want string
	}{
		{"error code", `{"id":"` + id + `","status":"declined","error_code":"` + private + `"}`, "payment ended with status declined"},
		{"unknown status", `{"id":"` + id + `","status":"` + private + `"}`, "unknown payment status"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newRecorder(t, jsonHandler(map[string]route{"/payments/" + id: {http.StatusOK, tc.payment}}))
			sentry := newFakeSentry(t)
			bin := buildRelease(t, sentry.dsn())
			result, _ := runBinary(t, bin, map[string]string{"NOTTE_API_URL": api.URL, "NOTTE_API_KEY": "sk-notte-telemetry-payment-test"},
				"-o", "json", "payment", "wait", id)
			requireFailure(t, result)
			if !strings.Contains(result.Stderr, private) {
				t.Fatalf("stderr lost the API's text: %s", result.Stderr)
			}
			requireReportOmits(t, sentry, "payment wait", tc.want, private)
		})
	}
}
