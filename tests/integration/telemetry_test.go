//go:build integration

package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// sentryEvent is the part of a Sentry event the tests read.
type sentryEvent struct {
	Level       string            `json:"level"`
	Release     string            `json:"release"`
	Environment string            `json:"environment"`
	ServerName  string            `json:"server_name"`
	Tags        map[string]string `json:"tags"`
	Fingerprint []string          `json:"fingerprint"`
	User        map[string]any    `json:"user"`
	Exception   []struct {
		Type       string `json:"type"`
		Value      string `json:"value"`
		Stacktrace *struct {
			Frames []struct {
				Function string `json:"function"`
				Filename string `json:"filename"`
				AbsPath  string `json:"abs_path"`
			} `json:"frames"`
		} `json:"stacktrace"`
	} `json:"exception"`
}

// fakeSentry receives the envelopes a release build sends.
type fakeSentry struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies [][]byte
}

func newFakeSentry(t *testing.T) *fakeSentry {
	f := &fakeSentry{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body.Bytes())
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeSentry) dsn() string {
	return "http://publickey@" + strings.TrimPrefix(f.server.URL, "http://") + "/1"
}

// events returns every event received so far, and the raw bodies.
func (f *fakeSentry) events(t *testing.T) ([]sentryEvent, string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var events []sentryEvent
	var raw strings.Builder
	for _, body := range f.bodies {
		raw.Write(body)
		scanner := bufio.NewScanner(bytes.NewReader(body))
		scanner.Buffer(make([]byte, 1<<20), 1<<24)
		for scanner.Scan() {
			line := scanner.Bytes()
			if !bytes.Contains(line, []byte(`"exception"`)) {
				continue
			}
			var e sentryEvent
			if err := json.Unmarshal(line, &e); err != nil {
				t.Fatalf("invalid event: %v", err)
			}
			events = append(events, e)
		}
	}
	return events, raw.String()
}

// buildRelease builds the CLI as a release is built, with a DSN and the
// test-only panic command.
func buildRelease(t *testing.T, dsn string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "notte")
	cmd := exec.Command("go", "build", "-tags", "telemetry_selftest",
		"-ldflags", "-X main.version=0.0.0-telemetry-test -X main.sentryDSN="+dsn, "-o", bin, "./cmd/notte")
	cmd.Dir = getProjectRoot()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	return bin
}

// runBinary runs a built CLI with its own config directory.
func runBinary(t *testing.T, bin string, env map[string]string, args ...string) (CLIResult, time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(),
		"NOTTE_API_KEY="+os.Getenv("NOTTE_API_KEY"),
		"NOTTE_CONFIG_DIR="+t.TempDir(),
		"NOTTE_NO_UPDATE_CHECK=1",
		"NOTTE_TELEMETRY=", "DO_NOT_TRACK=",
	)
	if apiURL := os.Getenv("NOTTE_API_URL"); apiURL != "" {
		cmd.Env = append(cmd.Env, "NOTTE_API_URL="+apiURL)
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)
	code := 0
	if exitErr, ok := err.(*exec.ExitError); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	return CLIResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: code}, elapsed
}

// A failed command against the real API is reported once, tagged, without the
// value of any flag.
func TestTelemetryReportsAFailedCommandOnce(t *testing.T) {
	sentry := newFakeSentry(t)
	bin := buildRelease(t, sentry.dsn())
	const missing = "7f3c2b1a-0d9e-4c8b-a7f6-e5d4c3b2a190"

	result, _ := runBinary(t, bin, nil, "-o", "json", "sessions", "status", "--session-id", missing)
	if result.ExitCode != 4 {
		t.Fatalf("exit code %d, want 4 (not found)\nstderr: %s", result.ExitCode, result.Stderr)
	}
	events, raw := sentry.events(t)
	if len(events) != 1 {
		t.Fatalf("received %d events, want 1", len(events))
	}
	e := events[0]
	want := map[string]string{
		"command": "sessions status",
		"flags":   "output,session-id",
		"output":  "json",
		"kind":    "user",
		"code":    "not_found",
	}
	for k, v := range want {
		if e.Tags[k] != v {
			t.Errorf("tag %s = %q, want %q", k, e.Tags[k], v)
		}
	}
	if e.Release != "notte-cli@0.0.0-telemetry-test" || e.Environment != "prod" {
		t.Errorf("release %q environment %q", e.Release, e.Environment)
	}
	host, _ := os.Hostname()
	for _, leaked := range []string{missing, os.Getenv("NOTTE_API_KEY"), host} {
		if leaked != "" && strings.Contains(raw, leaked) {
			t.Errorf("the report contains a private value (%d chars)", len(leaked))
		}
	}
	if id, _ := e.User["id"].(string); id == "" || len(e.User) != 1 {
		t.Errorf("user = %v, want only an install ID", e.User)
	}
}

// A failed upload names the file the user gave: the report must not.
func TestTelemetryLeavesOutTheFileArgument(t *testing.T) {
	sentry := newFakeSentry(t)
	bin := buildRelease(t, sentry.dsn())
	result, _ := runBinary(t, bin, nil, "files", "upload", "clients/payroll.csv",
		"--session-id", "7f3c2b1a-0d9e-4c8b-a7f6-e5d4c3b2a190", "--output", "/private/report.json")
	if result.ExitCode == 0 || !strings.Contains(result.Stderr, "clients/payroll.csv") {
		t.Fatalf("exit code %d, want the missing file reported to the user\nstderr: %s", result.ExitCode, result.Stderr)
	}
	events, raw := sentry.events(t)
	if len(events) != 1 {
		t.Fatalf("received %d events, want 1", len(events))
	}
	for _, leaked := range []string{"payroll", "clients", "private", "report.json"} {
		if strings.Contains(raw, leaked) {
			t.Errorf("the report contains %q: %s", leaked, events[0].Exception[0].Value)
		}
	}
	if events[0].Tags["output"] != "text" || events[0].Tags["command"] != "files upload" {
		t.Errorf("tags %v", events[0].Tags)
	}
}

// A panic is reported once with its stack, then still crashes the process.
func TestTelemetryReportsAPanicOnce(t *testing.T) {
	sentry := newFakeSentry(t)
	bin := buildRelease(t, sentry.dsn())

	result, _ := runBinary(t, bin, nil, "telemetry-selftest-panic")
	if result.ExitCode != 2 || !strings.Contains(result.Stderr, "index out of range") {
		t.Fatalf("exit code %d, want a Go panic (2)\nstderr: %s", result.ExitCode, result.Stderr)
	}
	events, _ := sentry.events(t)
	if len(events) != 1 {
		t.Fatalf("received %d events, want 1", len(events))
	}
	e := events[0]
	if e.Level != "fatal" || e.Tags["kind"] != "bug" || e.Tags["command"] != "telemetry-selftest-panic" {
		t.Fatalf("level %q tags %v", e.Level, e.Tags)
	}
	value := e.Exception[0]
	if value.Type != "panic" || !strings.Contains(value.Value, "index out of range") || value.Stacktrace == nil {
		t.Fatalf("exception %+v", value)
	}
	found := false
	for _, f := range value.Stacktrace.Frames {
		found = found || strings.HasSuffix(f.AbsPath, "telemetry_selftest.go") || strings.HasSuffix(f.Filename, "telemetry_selftest.go")
	}
	if !found {
		t.Error("the panicking command is not in the stack")
	}
}

// Success, opt-out and the absence of a DSN send nothing.
func TestTelemetrySendsNothing(t *testing.T) {
	sentry := newFakeSentry(t)
	bin := buildRelease(t, sentry.dsn())
	failing := []string{"-o", "json", "sessions", "status", "--session-id", "7f3c2b1a-0d9e-4c8b-a7f6-e5d4c3b2a190"}

	if result, _ := runBinary(t, bin, nil, "version"); result.ExitCode != 0 {
		t.Fatalf("version failed: %s", result.Stderr)
	}
	for _, env := range []map[string]string{{"NOTTE_TELEMETRY": "0"}, {"DO_NOT_TRACK": "1"}} {
		if result, _ := runBinary(t, bin, env, failing...); result.ExitCode != 4 {
			t.Fatalf("exit code %d, want 4\nstderr: %s", result.ExitCode, result.Stderr)
		}
		if result, _ := runBinary(t, bin, env, "telemetry-selftest-panic"); result.ExitCode != 2 {
			t.Fatalf("exit code %d, want 2", result.ExitCode)
		}
	}
	dev := buildRelease(t, "")
	if result, _ := runBinary(t, dev, nil, failing...); result.ExitCode != 4 {
		t.Fatalf("exit code %d, want 4", result.ExitCode)
	}
	sentry.mu.Lock()
	defer sentry.mu.Unlock()
	if len(sentry.bodies) != 0 {
		t.Fatalf("received %d requests, want none", len(sentry.bodies))
	}
}

// With Sentry unreachable, a failure still prints the same error and exits
// within the flush cap.
func TestTelemetryOfflineKeepsTheErrorAndExitsQuickly(t *testing.T) {
	// A listener that accepts connections and never answers: the worst case,
	// a firewall that drops instead of refusing.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var held []net.Conn
	var heldMu sync.Mutex
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			heldMu.Lock()
			held = append(held, conn)
			heldMu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		heldMu.Lock()
		defer heldMu.Unlock()
		for _, conn := range held {
			_ = conn.Close()
		}
	})
	blackhole := buildRelease(t, "http://publickey@"+listener.Addr().String()+"/1")
	dev := buildRelease(t, "")
	args := []string{"-o", "json", "sessions", "status", "--session-id", "7f3c2b1a-0d9e-4c8b-a7f6-e5d4c3b2a190"}

	want, devTime := runBinary(t, dev, nil, args...)
	got, elapsed := runBinary(t, blackhole, nil, args...)
	if got.ExitCode != want.ExitCode || got.Stderr != want.Stderr || got.Stdout != want.Stdout {
		t.Fatalf("output changed:\nwant %d %q\ngot  %d %q", want.ExitCode, want.Stderr, got.ExitCode, got.Stderr)
	}
	if extra := elapsed - devTime; extra > 3*time.Second {
		t.Fatalf("failure took %s longer with Sentry unreachable, want at most about 2s", extra)
	}
}
