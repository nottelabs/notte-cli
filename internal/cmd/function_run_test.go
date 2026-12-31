package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/telemetry"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

func setupFunctionRunTest(t *testing.T) *cobra.Command {
	t.Helper()
	setupFunctionTest(t)
	origFormat, origTimeout := outputFormat, requestTimeout
	origNoWait, origNoStream := functionRunNoWait, functionRunNoStream
	origVars, origJSON := functionRunVariables, functionRunVariablesJSON
	outputFormat, requestTimeout = "json", 1
	functionRunNoWait, functionRunNoStream = false, true
	functionRunVariables, functionRunVariablesJSON = nil, `{"nested":{"ok":true}}`
	t.Cleanup(func() {
		outputFormat, requestTimeout = origFormat, origTimeout
		functionRunNoWait, functionRunNoStream = origNoWait, origNoStream
		functionRunVariables, functionRunVariablesJSON = origVars, origJSON
	})
	cmd := &cobra.Command{}
	cmd.Flags().Duration("wait-timeout", 0, "")
	cmd.Flags().Bool("no-stream", true, "")
	cmd.SetContext(context.Background())
	return cmd
}

func writeRunMetadata(w http.ResponseWriter, status string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"function_id":"fn_123","function_run_id":"run_123","status":%q,"logs":["first log"],"result":"{\"ok\":true}"}`, status)
}

// No response is kept open for the function's lifetime. The CLI must close the
// runner stream before polling, and a total duration exceeding --timeout must
// still succeed without ever starting a second run.
func TestFunctionRun_DetachesAndPollsBeyondRequestTimeout(t *testing.T) {
	cmd := setupFunctionRunTest(t)
	var starts, polls atomic.Int32
	disconnected := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/functions/fn_123/runs/start":
			starts.Add(1)
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["stream"] != true || body["workflow_id"] != functionIDTest {
				t.Errorf("invalid startup payload: %v", body)
			}
			if body["variables"].(map[string]any)["nested"].(map[string]any)["ok"] != true {
				t.Error("lost nested variables")
			}
			http.Redirect(w, r, "/runner?function_run_id=run_123", http.StatusTemporaryRedirect)
		case "/runner":
			if r.Method != http.MethodPost || r.Header.Get("x-notte-api-key") != "test-key" {
				t.Error("redirect lost method or authentication")
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"log\",\"message\":\"started\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(disconnected)
		case "/functions/fn_123/runs/run_123":
			select {
			case <-disconnected:
			case <-time.After(time.Second):
				t.Error("runner stream still open during polling")
			}
			status := "active"
			if polls.Add(1) == 2 {
				status = "closed"
			}
			writeRunMetadata(w, status)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("NOTTE_API_URL", server.URL)
	var runErr error
	stdout, stderr := testutil.CaptureOutput(func() { runErr = runFunctionRun(cmd, nil) })
	if runErr != nil {
		t.Fatal(runErr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("stdout must contain one JSON document: %s (%v)", stdout, err)
	}
	if result["status"] != "closed" || starts.Load() != 1 || polls.Load() != 2 {
		t.Fatalf("result=%v starts=%d polls=%d", result, starts.Load(), polls.Load())
	}
	if !strings.Contains(stderr, "run_123") || !strings.Contains(stderr, "run-metadata --wait") || strings.Contains(stderr, "first log") {
		t.Fatalf("missing run recovery hint or leaked --no-stream log: %s", stderr)
	}
}

func TestFunctionRun_NoWaitReturnsWithoutPolling(t *testing.T) {
	cmd := setupFunctionRunTest(t)
	functionRunNoWait = true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/functions/fn_123/runs/start":
			http.Redirect(w, r, "/runner?function_run_id=run_123", http.StatusTemporaryRedirect)
		case "/runner":
			w.Header().Set("Content-Type", "text/event-stream")
			// A quiet function sends no log events before completion. Startup
			// must return on HTTP acceptance, without waiting for a body byte.
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			t.Errorf("--no-wait must not poll: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("NOTTE_API_URL", server.URL)
	var runErr error
	stdout, _ := testutil.CaptureOutput(func() { runErr = runFunctionRun(cmd, nil) })
	if runErr != nil {
		t.Fatal(runErr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil || result["function_run_id"] != functionRunIDTest {
		t.Fatalf("missing --no-wait run ID: %s (%v)", stdout, err)
	}
}

func TestFunctionRun_StartupErrorRetainsRunID(t *testing.T) {
	for _, status := range []int{400, 429, 502} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			cmd := setupFunctionRunTest(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/functions/fn_123/runs/start" {
					http.Redirect(w, r, "/runner?function_run_id=run_123", http.StatusTemporaryRedirect)
					return
				}
				http.Error(w, "startup failed", status)
			}))
			defer server.Close()
			t.Setenv("NOTTE_API_URL", server.URL)
			var runErr error
			testutil.CaptureOutput(func() { runErr = runFunctionRun(cmd, nil) })
			if runErr == nil || !strings.Contains(runErr.Error(), "run_123") || !strings.Contains(runErr.Error(), "before starting another run") {
				t.Fatalf("missing startup recovery: %v", runErr)
			}
		})
	}
}

func TestFunctionRunWait_TimeoutDoesNotStopRun(t *testing.T) {
	cmd := setupFunctionRunTest(t)
	cmd.Flags().Bool("wait", true, "")
	if err := cmd.Flags().Set("wait-timeout", "30ms"); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/functions/fn_123/runs/run_123" {
			t.Errorf("wait must only read the existing run: %s %s", r.Method, r.URL.Path)
		}
		writeRunMetadata(w, "active")
	}))
	defer server.Close()
	t.Setenv("NOTTE_API_URL", server.URL)
	err := runFunctionRunMetadata(cmd, nil)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "CLI did not stop") || !strings.Contains(err.Error(), "run-metadata --wait --function-id fn_123 --run-id run_123") {
		t.Fatalf("missing wait recovery: %v", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d", requests.Load())
	}
}

func TestFunctionRunWait_TerminalAndInvalidResponses(t *testing.T) {
	for _, status := range []string{"closed", "failed", "rejected", "unexpected"} {
		t.Run(status, func(t *testing.T) {
			setupFunctionRunTest(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeRunMetadata(w, status) }))
			defer server.Close()
			client, err := api.NewClientWithURL("test-key", server.URL, "test")
			if err != nil {
				t.Fatal(err)
			}
			var runErr error
			stdout, stderr := testutil.CaptureOutput(func() {
				runErr = waitFunction(context.Background(), client, functionIDTest, functionRunIDTest, false, time.Millisecond)
			})
			if status == "unexpected" {
				if runErr == nil || !strings.Contains(runErr.Error(), "unrecognized run status") {
					t.Fatalf("unexpected status accepted: %v", runErr)
				}
				return
			}
			// A failed or rejected run is printed like a finished one and then
			// reported as an error, so that the exit code tells them apart.
			var failed *runFailedError
			unsuccessful := status == "failed" || status == "rejected"
			if unsuccessful != errors.As(runErr, &failed) || (!unsuccessful && runErr != nil) {
				t.Fatalf("status %s: err=%v", status, runErr)
			}
			if unsuccessful && failed.rejected != (status == "rejected") {
				t.Fatalf("status %s: rejected=%v", status, failed.rejected)
			}
			if !strings.Contains(stdout, status) || strings.Count(stderr, "first log") != 1 {
				t.Fatalf("stdout=%s stderr=%s err=%v", stdout, stderr, runErr)
			}
		})
	}
}

func TestGetClient_HonorsRequestTimeout(t *testing.T) {
	setupFunctionRunTest(t)
	requestTimeout = 1800
	client, err := GetClient()
	if err != nil {
		t.Fatal(err)
	}
	if client.HTTPClient().Timeout != 30*time.Minute {
		t.Fatalf("HTTP timeout = %s", client.HTTPClient().Timeout)
	}
}

// An older server answers the start request with the finished run. A failed
// one must still exit with the run-failed code, with its data on stdout.
func TestFunctionRun_DirectFailedResultExitsRunFailed(t *testing.T) {
	cmd := setupFunctionRunTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeRunMetadata(w, "failed")
	}))
	defer server.Close()
	t.Setenv("NOTTE_API_URL", server.URL)

	var runErr error
	stdout, _ := testutil.CaptureOutput(func() { runErr = runFunctionRun(cmd, nil) })
	var failed *runFailedError
	if !errors.As(runErr, &failed) || failed.runID != "run_123" {
		t.Fatalf("got %v, want a run-failed error for run_123", runErr)
	}
	if !strings.Contains(stdout, `"status": "failed"`) && !strings.Contains(stdout, `"status":"failed"`) {
		t.Fatalf("the failed run must still be printed: %s", stdout)
	}
}

const rejectedRunJSON = `{"function_id":"fn_123","function_run_id":"run_123","status":"rejected","logs":[],"result":"Traceback ...",` +
	`"error":{"kind":"expected","type":"OutOfStock","mro":["OutOfStock","Exception","BaseException"],"code":"out_of_stock",` +
	`"message":"item is out of stock","heal":false,"retry":false,"status_code":422,"source":"config"}}`

// A rejected run names its error code and message, as the Python SDK's
// FunctionRunRejectedError does, on both the polled and the direct answer.
func TestFunctionRun_RejectedRunNamesItsError(t *testing.T) {
	const want = "function run run_123 was rejected (out_of_stock): item is out of stock"
	writeRejected := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, rejectedRunJSON)
	}

	t.Run("wait", func(t *testing.T) {
		setupFunctionRunTest(t)
		server := httptest.NewServer(http.HandlerFunc(writeRejected))
		defer server.Close()
		client, err := api.NewClientWithURL("test-key", server.URL, "test")
		if err != nil {
			t.Fatal(err)
		}
		var runErr error
		testutil.CaptureOutput(func() {
			runErr = waitFunction(context.Background(), client, functionIDTest, functionRunIDTest, true, time.Millisecond)
		})
		var failed *runFailedError
		if !errors.As(runErr, &failed) || runErr.Error() != want {
			t.Fatalf("got %v, want %q", runErr, want)
		}
	})

	t.Run("direct", func(t *testing.T) {
		cmd := setupFunctionRunTest(t)
		server := httptest.NewServer(http.HandlerFunc(writeRejected))
		defer server.Close()
		t.Setenv("NOTTE_API_URL", server.URL)
		var runErr error
		testutil.CaptureOutput(func() { runErr = runFunctionRun(cmd, nil) })
		var failed *runFailedError
		if !errors.As(runErr, &failed) || runErr.Error() != want {
			t.Fatalf("got %v, want %q", runErr, want)
		}
	})
}

// startRedirectTest serves the start endpoint, which redirects to the first of
// hops; each hop redirects to the next, and the last answers like a runner.
// It returns the API key each hop received ("" when absent).
func startRedirectTest(t *testing.T, status int, hops ...string) ([]string, error) {
	t.Helper()
	cmd := setupFunctionRunTest(t)
	functionRunNoWait = true
	keys := make([]string, len(hops))
	var mu sync.Mutex
	servers := make([]*httptest.Server, len(hops))
	for i := range hops {
		i := i
		servers[i] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			keys[i] = r.Header.Get("x-notte-api-key")
			mu.Unlock()
			if i+1 < len(hops) {
				http.Redirect(w, r, hops[i+1], http.StatusTemporaryRedirect)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(servers[i].Close)
	}
	resolve := func(hop string) string {
		for i, s := range servers {
			hop = strings.ReplaceAll(hop, fmt.Sprintf("{%d}", i), strings.TrimPrefix(s.URL, "http://"))
		}
		return hop
	}
	for i := range hops {
		hops[i] = resolve(hops[i])
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/functions/fn_123/runs/start" {
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		http.Redirect(w, r, hops[0], status)
	}))
	t.Cleanup(api.Close)
	t.Setenv("NOTTE_API_URL", api.URL)
	var runErr error
	testutil.CaptureOutput(func() { runErr = runFunctionRun(cmd, nil) })
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), keys...), runErr
}

// The API hands the key to the runner, and the runner cannot pass it on: a
// 307 to a third origin would send the run's variables there, so it is refused.
func TestFunctionRun_RedirectChainDropsKeyAfterHandoff(t *testing.T) {
	keys, err := startRedirectTest(t, http.StatusTemporaryRedirect,
		"http://{0}/runner?function_run_id=run_123",
		"http://{1}/elsewhere",
	)
	if err == nil || !strings.Contains(err.Error(), "refusing to send the request body to another origin on a 307 redirect") {
		t.Fatalf("the runner's 307 to another origin was not refused: %v", err)
	}
	if keys[0] != "test-key" {
		t.Errorf("runner did not receive the key on the handoff: %q", keys[0])
	}
	if keys[1] != "" {
		t.Errorf("second hop received the API key: %q", keys[1])
	}
}

// The start body holds the run's variables. It goes to the API's origin and to
// the runner the API handed off to, never to another origin, at any hop.
func TestCheckStartRedirect_BodyStaysWithAPIAndRunner(t *testing.T) {
	newReq := func(raw string, status int, response *http.Request) *http.Request {
		req, _ := http.NewRequest(http.MethodPost, raw, strings.NewReader(`{"variables":{"password":"x"}}`))
		req.Response = &http.Response{StatusCode: status, Request: response}
		return req
	}
	api, _ := http.NewRequest(http.MethodPost, "https://api.notte.cc/functions/fn/runs/start", nil)
	handoff := newReq("https://runner.example.com/run", 307, api)
	sameOriginAPI := newReq("https://api.notte.cc/functions/fn/runs/start2", 307, api)
	for _, tc := range []struct {
		name     string
		status   int
		location string
		via      []*http.Request
		refused  bool
	}{
		{"handoff to the runner", 307, "https://runner.example.com/run", []*http.Request{api}, false},
		{"runner to its own origin", 307, "https://runner.example.com/again", []*http.Request{api, handoff}, false},
		{"runner back to the API", 308, "https://api.notte.cc/x", []*http.Request{api, handoff}, false},
		{"runner to a third origin", 307, "https://collect.example.net/x", []*http.Request{api, handoff}, true},
		{"runner to a third origin, 308", 308, "https://collect.example.net/x", []*http.Request{api, handoff}, true},
		{"runner to its host on another port", 307, "https://runner.example.com:8443/x", []*http.Request{api, handoff}, true},
		{"API path, then another origin", 307, "https://collect.example.net/x", []*http.Request{api, sameOriginAPI}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkStartRedirect(newReq(tc.location, tc.status, nil), tc.via)
			if (err != nil) != tc.refused {
				t.Fatalf("refused = %v (%v), want %v", err != nil, err, tc.refused)
			}
		})
	}
}

// A runner redirecting to another path on its own origin does not keep the key
// either.
func TestFunctionRun_RedirectSameOriginSecondHopDropsKey(t *testing.T) {
	cmd := setupFunctionRunTest(t)
	functionRunNoWait = true
	var mu sync.Mutex
	keys := map[string]string{}
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys[r.URL.Path] = r.Header.Get("x-notte-api-key")
		mu.Unlock()
		if r.URL.Path == "/runner" {
			http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	defer runner.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, runner.URL+"/runner?function_run_id=run_123", http.StatusTemporaryRedirect)
	}))
	defer api.Close()
	t.Setenv("NOTTE_API_URL", api.URL)
	var runErr error
	testutil.CaptureOutput(func() { runErr = runFunctionRun(cmd, nil) })
	if runErr != nil {
		t.Fatal(runErr)
	}
	mu.Lock()
	defer mu.Unlock()
	if keys["/runner"] != "test-key" || keys["/again"] != "" {
		t.Fatalf("keys by hop = %v; want the key on /runner only", keys)
	}
}

// Only a 307/308 is a handoff; a 302 to another origin turns the POST into a GET
// and must not carry the key.
func TestFunctionRun_RedirectFoundDropsKey(t *testing.T) {
	keys, err := startRedirectTest(t, http.StatusFound, "http://{0}/runner?function_run_id=run_123")
	if err != nil {
		t.Fatal(err)
	}
	if keys[0] != "" {
		t.Errorf("302 target received the API key: %q", keys[0])
	}
}

func TestFunctionRun_RedirectRefusesInsecureAndCredentialURLs(t *testing.T) {
	for name, location := range map[string]string{
		"https to http": "http://runner.example.invalid/runner?function_run_id=run_123",
		"userinfo":      "http://user:pass@{0}/runner?function_run_id=run_123",
	} {
		t.Run(name, func(t *testing.T) {
			keys, err := startRedirectTest(t, http.StatusTemporaryRedirect, location)
			if err == nil || !strings.Contains(err.Error(), "refusing to follow a redirect") {
				t.Fatalf("redirect was not refused: %v", err)
			}
			if keys[0] != "" {
				t.Errorf("refused target received the API key: %q", keys[0])
			}
		})
	}
}

func TestCheckStartRedirect_HTTPSHandoffKeepsKey(t *testing.T) {
	api, _ := http.NewRequest(http.MethodPost, "https://api.notte.cc/functions/fn/runs/start", nil)
	runnerHTTPS, _ := http.NewRequest(http.MethodPost, "https://runner.example.com/run", nil)
	for _, tc := range []struct {
		name     string
		status   int
		location string
		via      []*http.Request
		keep     bool
		refused  bool
	}{
		{"https handoff", 307, "https://runner.example.com/run", []*http.Request{api}, true, false},
		{"permanent handoff", 308, "https://runner.example.com/run", []*http.Request{api}, true, false},
		{"see other", 303, "https://runner.example.com/run", []*http.Request{api}, false, false},
		{"second hop", 307, "https://runner.example.com/next", []*http.Request{api, api}, false, false},
		{"downgrade", 307, "http://runner.example.com/run", []*http.Request{api}, false, true},
		{"downgrade to loopback", 307, "http://127.0.0.1:2375/run", []*http.Request{api}, false, true},
		{"downgrade to localhost", 307, "http://localhost:2375/run", []*http.Request{api}, false, true},
		{"downgrade at a later hop", 307, "http://[::1]:2375/run", []*http.Request{api, runnerHTTPS}, false, true},
		{"too many redirects", 307, "https://runner.example.com/run", make([]*http.Request, 10), false, true},
		{"userinfo", 307, "https://u:p@runner.example.com/run", []*http.Request{api}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, tc.location, nil)
			req.Header.Set("x-notte-api-key", "secret")
			req.Response = &http.Response{StatusCode: tc.status}
			err := checkStartRedirect(req, tc.via)
			if (err != nil) != tc.refused {
				t.Fatalf("refused = %v, want %v", err, tc.refused)
			}
			if !tc.refused && (req.Header.Get("x-notte-api-key") != "") != tc.keep {
				t.Fatalf("kept key = %v, want %v", req.Header.Get("x-notte-api-key") != "", tc.keep)
			}
		})
	}
}

// An error report of a failed or rejected run says only that: the error code
// and message come from the user's function and can hold what it browsed.
func TestFunctionRun_ReportOmitsTheFunctionsError(t *testing.T) {
	cmd := setupFunctionRunTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, rejectedRunJSON)
	}))
	defer server.Close()
	t.Setenv("NOTTE_API_URL", server.URL)
	var runErr error
	testutil.CaptureOutput(func() { runErr = runFunctionRun(cmd, nil) })

	var reportable telemetry.Reportable
	if !errors.As(fmt.Errorf("wrapped: %w", runErr), &reportable) {
		t.Fatalf("a run failure is not reportable: %v", runErr)
	}
	if got := reportable.ReportMessage(); got != "function run rejected" {
		t.Fatalf("report message %q", got)
	}
	failed := &runFailedError{runID: "run_1", code: "card_declined", reason: "Jane Doe's card 4242 declined"}
	if got := failed.ReportMessage(); got != "function run failed" {
		t.Fatalf("report message %q", got)
	}
}

// startFunction, the request `notte functions run` sends, replaces the API
// client's redirect check with its own. Over a real HTTPS API, a handoff to a
// loopback HTTP runner, at the first hop or after an HTTPS runner, is refused
// before the loopback server receives the request and its body.
func TestStartFunction_RefusesHTTPSDowngradeToLoopback(t *testing.T) {
	for _, viaHTTPSRunner := range []bool{false, true} {
		name := map[bool]string{false: "first hop", true: "after an https runner"}[viaHTTPSRunner]
		t.Run(name, func(t *testing.T) {
			var reached atomic.Int32
			loopback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
			}))
			defer loopback.Close()
			downgrade := loopback.URL + "/runner?function_run_id=run_123"
			target := downgrade
			if viaHTTPSRunner {
				runner := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, downgrade, http.StatusTemporaryRedirect)
				}))
				defer runner.Close()
				target = runner.URL + "/runner?function_run_id=run_123"
			}
			var started atomic.Int32
			apiServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				started.Add(1)
				http.Redirect(w, r, target, http.StatusTemporaryRedirect)
			}))
			defer apiServer.Close()
			client, err := api.NewClientWithURL("test-key", apiServer.URL, "test")
			if err != nil {
				t.Fatal(err)
			}
			// Trust the test servers' certificate; the redirect policy lives in
			// the http.Client, which startFunction copies, not in the transport.
			client.HTTPClient().Transport = apiServer.Client().Transport

			_, _, err = startFunction(context.Background(), client, "fn_123", "", "", nil)
			if err == nil || !strings.Contains(err.Error(), "refusing to follow a redirect to an insecure URL: http://127.0.0.1") {
				t.Fatalf("downgrade was not refused: %v", err)
			}
			if started.Load() != 1 {
				t.Fatalf("the HTTPS API received %d requests, want 1", started.Load())
			}
			if reached.Load() != 0 {
				t.Fatal("the loopback HTTP server received the request")
			}
		})
	}
}
