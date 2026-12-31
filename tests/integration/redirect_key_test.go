//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The real API never answers these requests with a redirect, so CI cannot make
// it send one. These tests run the real notte command against local servers
// that stand in for the API and record what each hop receives. Manual check
// against the real API: `notte functions run --function-id <id> --no-wait`
// still starts the run (the API's 307 handoff to the runner keeps the key),
// and `notte login` still completes.

// recorder is a server that records the API key and body of every request.
type recorder struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

type recordedRequest struct {
	Path, Key, Body string
}

func newRecorder(t *testing.T, next http.HandlerFunc) *recorder {
	t.Helper()
	r := &recorder{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.requests = append(r.requests, recordedRequest{req.URL.Path, req.Header.Get("x-notte-api-key"), string(body)})
		r.mu.Unlock()
		next(w, req)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *recorder) recorded() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedRequest(nil), r.requests...)
}

// `notte functions run`: the API's 307 hands the key to the runner, and the
// runner cannot pass it on to a third server. (A 302 is followed as a GET
// without the body; a 307 to a third origin is refused, see
// TestFunctionRunRunnerCannotResendBody.)
func TestFunctionRunRedirectKeepsKeyOffSecondHop(t *testing.T) {
	const key = "sk-notte-redirect-test-key"
	elsewhere := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	})
	runner := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/collect", http.StatusFound)
	})
	api := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/functions/fn_redirect/runs/start" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, runner.URL+"/runner?function_run_id=run_redirect", http.StatusTemporaryRedirect)
	})

	result := runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY":         key,
		"NOTTE_API_URL":         api.URL,
		"NOTTE_CONFIG_DIR":      t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1",
	}, "functions", "run", "--function-id", "fn_redirect", "--no-wait")

	started := api.recorded()
	if len(started) != 1 || started[0].Key != key {
		t.Fatalf("API did not receive the start request with the key: %+v\nstderr: %s", started, result.Stderr)
	}
	handoff := runner.recorded()
	if len(handoff) != 1 || handoff[0].Key != key {
		t.Fatalf("runner did not receive the key on the API's handoff: %+v\nstderr: %s", handoff, result.Stderr)
	}
	for _, r := range elsewhere.recorded() {
		if r.Key != "" {
			t.Fatalf("the runner's redirect forwarded the API key to another server: %+v", r)
		}
	}
	requireSuccess(t, result)
	var run struct {
		RunID string `json:"function_run_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &run); err != nil || run.RunID != "run_redirect" {
		t.Fatalf("unexpected output: %s (%v)", result.Stdout, err)
	}
}

// `notte functions run` refuses a redirect to a URL with credentials and does
// not send it the key.
func TestFunctionRunRefusesRedirectWithURLCredentials(t *testing.T) {
	const key = "sk-notte-redirect-test-key"
	runner := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	})
	api := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		target := strings.Replace(runner.URL, "http://", "http://user:pass@", 1)
		http.Redirect(w, r, target+"/runner?function_run_id=run_redirect", http.StatusTemporaryRedirect)
	})

	result := runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY":         key,
		"NOTTE_API_URL":         api.URL,
		"NOTTE_CONFIG_DIR":      t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1",
	}, "functions", "run", "--function-id", "fn_redirect", "--no-wait")

	requireFailure(t, result)
	if !strings.Contains(result.Stderr+result.Stdout, "refusing to follow a redirect containing URL credentials") {
		t.Fatalf("expected the redirect to be refused, got:\nstdout: %s\nstderr: %s", result.Stdout, result.Stderr)
	}
	if got := runner.recorded(); len(got) != 0 {
		t.Fatalf("redirect target was contacted: %+v", got)
	}
}

// `notte login`: the token request carries the device code in its body, which
// a 307 would replay. The CLI reports the redirect instead of following it.
func TestLoginDoesNotFollowDeviceRedirects(t *testing.T) {
	elsewhere := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		// Before the fix this server received the replayed request. Answer
		// with a terminal OAuth error so the CLI never gets a key to store.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"access_denied"}`)
	})
	api := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/device/code":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"device_code":"secret-device-code","user_code":"ABCD-EFGH",`+
				`"verification_uri":"https://console.notte.cc/device","expires_in":30,"interval":1}`)
		default:
			http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
		}
	})

	result := runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY":         "",
		"NOTTE_API_URL":         api.URL,
		"NOTTE_CONFIG_DIR":      t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1",
	}, "login", "--no-browser")

	for _, r := range elsewhere.recorded() {
		t.Fatalf("redirect target received the device request: %+v", r)
	}
	requireFailure(t, result)
	if !strings.Contains(result.Stderr+result.Stdout, "307") {
		t.Fatalf("expected the redirect to be reported, got:\nstdout: %s\nstderr: %s", result.Stdout, result.Stderr)
	}
}

// Every API command: the client follows plain HTTP only between loopback
// servers, so a redirect to a remote plain-HTTP host is refused before it is
// sent (net/http would otherwise follow it, with a 307's body).
func TestAPIRedirectToRemotePlainHTTPIsRefused(t *testing.T) {
	loopback := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://runner.example.invalid/sessions", http.StatusTemporaryRedirect)
	})
	api := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		// A first loopback-to-loopback hop is still followed for local development.
		http.Redirect(w, r, loopback.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})

	result := runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY":         "sk-notte-redirect-test-key",
		"NOTTE_API_URL":         api.URL,
		"NOTTE_CONFIG_DIR":      t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1",
	}, "sessions", "list")

	requireFailure(t, result)
	if !strings.Contains(result.Stderr+result.Stdout, "refusing to follow a redirect to an insecure URL: http://runner.example.invalid") {
		t.Fatalf("expected the redirect to be refused, got:\nstdout: %s\nstderr: %s", result.Stdout, result.Stderr)
	}
	if got := loopback.recorded(); len(got) == 0 {
		t.Fatalf("the loopback-to-loopback hop was not followed\nstderr: %s", result.Stderr)
	}
}

// Every API command: a 307 or 308 to another origin would send the request
// body there again, and bodies carry credentials. The CLI refuses it before the
// other origin receives anything, at the first hop or after same-origin hops.
func TestAPIRedirectDoesNotResendBodyToAnotherOrigin(t *testing.T) {
	const canary = "CANARY-SECRET-VALUE-42"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"functions secrets set", []string{"functions", "secrets", "set", "API_KEY", canary}},
		{"vaults credentials add", []string{"vaults", "credentials", "add", "--vault-id", "vault_redirect",
			"--url", "https://example.com", "--email", "me@example.com", "--password", canary, "--mfa-secret", canary}},
	} {
		for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			t.Run(fmt.Sprintf("%s %d", tc.name, status), func(t *testing.T) {
				elsewhere := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, "{}")
				})
				var api *recorder
				api = newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
					// One same-origin hop first, which keeps the body.
					if !strings.HasPrefix(r.URL.Path, "/again") {
						http.Redirect(w, r, api.URL+"/again"+r.URL.Path, status)
						return
					}
					http.Redirect(w, r, elsewhere.URL+"/collect", status)
				})

				result := runCLIWithEnv(t, map[string]string{
					"NOTTE_API_KEY":         "sk-notte-redirect-test-key",
					"NOTTE_API_URL":         api.URL,
					"NOTTE_CONFIG_DIR":      t.TempDir(),
					"NOTTE_NO_UPDATE_CHECK": "1",
				}, tc.args...)

				if got := elsewhere.recorded(); len(got) != 0 {
					t.Fatalf("the other origin received the request: %+v", got)
				}
				requireFailure(t, result)
				if !strings.Contains(result.Stderr+result.Stdout, "refusing to send the request body to another origin") {
					t.Fatalf("expected the redirect to be refused, got:\nstdout: %s\nstderr: %s", result.Stdout, result.Stderr)
				}
				if got := api.recorded(); len(got) != 2 || !strings.Contains(got[1].Body, canary) {
					t.Fatalf("the same-origin hop did not receive the body: %+v", got)
				}
			})
		}
	}
}

// `notte functions run`: the run's variables go to the API and to the runner
// it hands off to, and the runner cannot send them on to a third origin.
func TestFunctionRunRunnerCannotResendBody(t *testing.T) {
	const canary = "CANARY-VARIABLE-42"
	elsewhere := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	})
	runner := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/collect", http.StatusTemporaryRedirect)
	})
	api := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, runner.URL+"/runner?function_run_id=run_redirect", http.StatusTemporaryRedirect)
	})

	result := runCLIWithEnv(t, map[string]string{
		"NOTTE_API_KEY":         "sk-notte-redirect-test-key",
		"NOTTE_API_URL":         api.URL,
		"NOTTE_CONFIG_DIR":      t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK": "1",
	}, "functions", "run", "--function-id", "fn_redirect", "--no-wait", "--var", "password="+canary)

	if got := elsewhere.recorded(); len(got) != 0 {
		t.Fatalf("the runner's redirect sent the request on: %+v", got)
	}
	if got := runner.recorded(); len(got) != 1 || !strings.Contains(got[0].Body, canary) {
		t.Fatalf("the runner did not receive the variables on the API's handoff: %+v\nstderr: %s", got, result.Stderr)
	}
	requireFailure(t, result)
	if !strings.Contains(result.Stderr+result.Stdout, "refusing to send the request body to another origin on a 307 redirect") {
		t.Fatalf("expected the redirect to be refused, got:\nstdout: %s\nstderr: %s", result.Stdout, result.Stderr)
	}
}
