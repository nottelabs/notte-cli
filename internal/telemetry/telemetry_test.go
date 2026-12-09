//go:build !js

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/config"
	apierrors "github.com/nottelabs/notte-cli/internal/errors"
)

type captured struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (c *captured) Flush(time.Duration) bool              { return true }
func (c *captured) FlushWithContext(context.Context) bool { return true }
func (c *captured) Configure(sentry.ClientOptions)        {}
func (c *captured) Close()                                {}
func (c *captured) SendEvent(e *sentry.Event) {
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
}
func (c *captured) all() []*sentry.Event { c.mu.Lock(); defer c.mu.Unlock(); return c.events }

// setup enables reporting into a fake transport with a private config dir.
func setup(t *testing.T, dsnValue string) *captured {
	t.Helper()
	config.SetTestConfigDir(t.TempDir())
	t.Cleanup(func() { config.SetTestConfigDir("") })
	t.Setenv(EnvTelemetry, "")
	t.Setenv("DO_NOT_TRACK", "")
	c := &captured{}
	transport = c
	t.Cleanup(func() { transport = nil; Init("dev", "") })
	Init("1.2.3", dsnValue)
	return c
}

const testDSN = "https://public@sentry.example.invalid/1"

// profilesSync builds "notte profiles sync" with --browser and --domain set
// to values that must never be sent.
func profilesSync(t *testing.T) *cobra.Command {
	t.Helper()
	root := &cobra.Command{Use: "notte"}
	root.PersistentFlags().StringP("output", "o", "text", "")
	profiles := &cobra.Command{Use: "profiles"}
	sync := &cobra.Command{Use: "sync", RunE: func(*cobra.Command, []string) error { return nil }}
	sync.Flags().String("browser", "", "")
	sync.Flags().StringSlice("domain", nil, "")
	sync.Flags().String("name", "", "")
	root.AddCommand(profiles)
	profiles.AddCommand(sync)
	root.SetArgs([]string{"profiles", "sync", "--browser", "firefox", "--domain", "secret-bank.example", "-o", "json"})
	executed, err := root.ExecuteC()
	if err != nil {
		t.Fatal(err)
	}
	return executed
}

func TestReportSendsOneScrubbedTaggedEvent(t *testing.T) {
	c := setup(t, testDSN)
	cmd := profilesSync(t)
	SetTag("browser", "firefox")
	err := fmt.Errorf("could not read cookies: %w", errors.New("SQL logic error: no such table: moz_cookies (1)"))

	Report(Failure{Err: err, Command: cmd, Code: "error", Output: "json"})
	Flush()

	events := c.all()
	if len(events) != 1 {
		t.Fatalf("sent %d events, want 1", len(events))
	}
	e := events[0]
	wantTags := map[string]string{
		"command": "profiles sync",
		"flags":   "browser,domain,output",
		"output":  "json",
		"kind":    "bug",
		"code":    "error",
		"browser": "firefox",
	}
	for k, v := range wantTags {
		if e.Tags[k] != v {
			t.Errorf("tag %s = %q, want %q", k, e.Tags[k], v)
		}
	}
	for _, k := range []string{"os", "arch", "install"} {
		if e.Tags[k] == "" {
			t.Errorf("tag %s missing", k)
		}
	}
	if e.Release != "notte-cli@1.2.3" || e.Environment != "prod" {
		t.Errorf("release %q environment %q", e.Release, e.Environment)
	}
	if e.ServerName != "" {
		t.Errorf("hostname sent: %q", e.ServerName)
	}
	if e.User.ID == "" || e.User.Email != "" || e.User.IPAddress != "" || e.User.Username != "" {
		t.Errorf("user = %+v, want only an install ID", e.User)
	}
	if got := Fingerprint(e); got != "profiles sync|could not read cookies: SQL logic error: no such table: moz_cookies (<n>)" {
		t.Errorf("fingerprint %q", got)
	}
	if strings.Contains(fmt.Sprintf("%+v", e), "secret-bank") {
		t.Error("a flag value reached the event")
	}

	// The install ID is stable across runs.
	Report(Failure{Err: err, Command: cmd, Code: "error", Output: "json"})
	if again := c.all()[1].User.ID; again != e.User.ID {
		t.Errorf("install ID changed: %q then %q", e.User.ID, again)
	}
}

func Fingerprint(e *sentry.Event) string { return strings.Join(e.Fingerprint, "|") }

func TestReportScrubsTheMessage(t *testing.T) {
	c := setup(t, testDSN)
	err := errors.New(`open /home/jane/.mozilla/firefox/p.default/cookies.sqlite: key sk-notte-4f2a9c1b8d7e6f5a4b3c2d1e0f for jane@example.com rejected by https://api.notte.cc/x?k=1`)
	Report(Failure{Err: err, Code: "error", Output: "text"})
	events := c.all()
	if len(events) != 1 {
		t.Fatalf("sent %d events, want 1", len(events))
	}
	got := events[0].Exception[0].Value
	for _, leaked := range []string{"jane", "p.default", "4f2a9c1b", "example.com", "api.notte.cc"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("event value %q contains %q", got, leaked)
		}
	}
}

func TestAPIErrorCodeGroups(t *testing.T) {
	c := setup(t, testDSN)
	err := &apierrors.APIError{StatusCode: 503, Code: "SERVICE_UNAVAILABLE", Message: "try again in 30 seconds"}
	Report(Failure{Err: err, Command: &cobra.Command{Use: "notte"}, Code: "api_error", Output: "text"})
	e := c.all()[0]
	if Fingerprint(e) != "(root)|SERVICE_UNAVAILABLE" || e.Tags["kind"] != "api" {
		t.Fatalf("fingerprint %q kind %q", Fingerprint(e), e.Tags["kind"])
	}
}

func TestNothingIsSent(t *testing.T) {
	err := errors.New("boom")
	cases := map[string]func(t *testing.T){
		"dev build without a DSN": func(t *testing.T) {},
		"NOTTE_TELEMETRY=0":       func(t *testing.T) { t.Setenv(EnvTelemetry, "0") },
		"DO_NOT_TRACK=1":          func(t *testing.T) { t.Setenv("DO_NOT_TRACK", "1") },
	}
	for name, configure := range cases {
		t.Run(name, func(t *testing.T) {
			dsnValue := testDSN
			if name == "dev build without a DSN" {
				dsnValue = ""
			}
			c := setup(t, dsnValue)
			configure(t)
			Report(Failure{Err: err, Code: "error"})
			func() {
				defer func() { _ = recover() }()
				defer func() {
					if r := recover(); r != nil {
						ReportPanic(r, nil, "text")
						panic(r)
					}
				}()
				panic("boom")
			}()
			Flush()
			if n := len(c.all()); n != 0 {
				t.Fatalf("sent %d events, want 0", n)
			}
			if client != nil {
				t.Fatal("a Sentry client was created")
			}
		})
	}
}

func TestCancelledCommandIsNotReported(t *testing.T) {
	c := setup(t, testDSN)
	Report(Failure{Err: fmt.Errorf("waiting for run: %w", context.Canceled), Code: "error"})
	if n := len(c.all()); n != 0 {
		t.Fatalf("sent %d events, want 0", n)
	}
}

func TestReportPanicKeepsTheStack(t *testing.T) {
	c := setup(t, testDSN)
	func() {
		defer func() { _ = recover() }()
		defer func() {
			if r := recover(); r != nil {
				ReportPanic(r, nil, "text")
				Flush()
				panic(r)
			}
		}()
		var profiles []string
		_ = profiles[len(os.Args)+1] // a real runtime panic: index out of range
	}()
	events := c.all()
	if len(events) != 1 {
		t.Fatalf("sent %d events, want 1", len(events))
	}
	e := events[0]
	if e.Level != sentry.LevelFatal || e.Tags["kind"] != "bug" || e.Exception[0].Type != "panic" {
		t.Fatalf("level %q kind %q type %q", e.Level, e.Tags["kind"], e.Exception[0].Type)
	}
	frames := e.Exception[0].Stacktrace.Frames
	found := false
	for _, f := range frames {
		if strings.Contains(f.Function, "TestReportPanicKeepsTheStack") {
			found = true
		}
	}
	if !found {
		t.Fatal("the panicking function is not in the stack")
	}
}

func TestKind(t *testing.T) {
	timeout := &net.OpError{Op: "dial", Err: errors.New("i/o timeout")}
	cases := []struct {
		err  error
		code string
		want string
	}{
		{errors.New("unknown flag: --nope"), "usage", KindUser},
		{&apierrors.AuthError{Reason: "invalid"}, "unauthorized", KindUser},
		{&apierrors.APIError{StatusCode: 422}, "api_error", KindUser},
		{&apierrors.APIError{StatusCode: 404}, "not_found", KindUser},
		{&apierrors.APIError{StatusCode: 502}, "api_error", KindAPI},
		{&apierrors.ValidationError{Field: "url"}, "error", KindUser},
		{fmt.Errorf("post: %w", timeout), "error", KindAPI},
		{fmt.Errorf("wait: %w", context.DeadlineExceeded), "error", KindAPI},
		{&apierrors.CircuitBreakerError{}, "error", KindAPI},
		{errors.New("browser state exceeds the 8 MiB sync limit"), "error", KindBug},
	}
	for _, tc := range cases {
		if got := Kind(tc.err, tc.code); got != tc.want {
			t.Errorf("Kind(%v, %q) = %q, want %q", tc.err, tc.code, got, tc.want)
		}
	}
}

func TestNoticeOnlyOnce(t *testing.T) {
	setup(t, testDSN)
	var b strings.Builder
	writeNotice(&b)
	if !strings.Contains(b.String(), "NOTTE_TELEMETRY=0") {
		t.Fatalf("notice does not say how to opt out: %q", b.String())
	}
	if !claimNotice() {
		t.Fatal("the first run did not claim the notice")
	}
	if claimNotice() {
		t.Fatal("the notice was claimed twice")
	}
}

// CLI processes started together share one install ID and show the notice
// once.
func TestStateUnderParallelRuns(t *testing.T) {
	setup(t, testDSN)
	var wg sync.WaitGroup
	ids := make([]string, 32)
	claimed := make([]bool, 32)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[i] = installID()
			claimed[i] = claimNotice()
		}()
	}
	wg.Wait()
	claims := 0
	for i, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("run %d got install ID %q, run 0 got %q", i, id, ids[0])
		}
		if claimed[i] {
			claims++
		}
	}
	if claims != 1 {
		t.Fatalf("the notice was claimed %d times, want once", claims)
	}
}

func TestReportRemovesTypedValues(t *testing.T) {
	c := setup(t, testDSN)
	root := &cobra.Command{Use: "notte"}
	root.PersistentFlags().StringP("output", "o", "text", "")
	files := &cobra.Command{Use: "files"}
	upload := &cobra.Command{Use: "upload", Args: cobra.ExactArgs(1), RunE: func(*cobra.Command, []string) error { return nil }}
	upload.Flags().String("session-id", "", "")
	root.AddCommand(files)
	files.AddCommand(upload)
	root.SetArgs([]string{"files", "upload", "Documents", "--session-id", "s-1234", "-o", "/private/report.json"})
	executed, err := root.ExecuteC()
	if err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(filepath.Join(t.TempDir(), "clients", "payroll.csv"))
	failures := []error{
		fmt.Errorf("failed to access file: %w", statErr),
		errors.New("path is a directory, not a file: Documents"),
		fmt.Errorf("session s-1234 is gone: %w", &fs.PathError{Op: "stat", Path: "notes", Err: fs.ErrNotExist}),
	}
	for _, failure := range failures {
		Report(Failure{Err: failure, Command: executed, Code: "error", Output: "/private/report.json"})
	}
	events := c.all()
	if len(events) != len(failures) {
		t.Fatalf("sent %d events, want %d", len(events), len(failures))
	}
	for _, e := range events {
		s := fmt.Sprintf("%v %v %v", e.Exception, e.Fingerprint, e.Tags)
		for _, leaked := range []string{"payroll", "clients", "Documents", "s-1234", "notes", "private", "report"} {
			if strings.Contains(s, leaked) {
				t.Errorf("event leaks %q: %s", leaked, s)
			}
		}
		if e.Tags["output"] != "text" {
			t.Errorf("output tag %q, want the effective mode", e.Tags["output"])
		}
	}
}

type siteError struct{ text string }

func (e siteError) Error() string         { return e.text }
func (e siteError) ReportMessage() string { return "page action failed: TimeoutError" }

func TestReportSendsOnlyWhatTheCLIWrote(t *testing.T) {
	c := setup(t, testDSN)
	Report(Failure{Err: fmt.Errorf("click: %w", siteError{"Timeout waiting for button 'Pay Jane Doe 420 EUR'"}), Code: "error"})
	Report(Failure{Err: errors.New("unknown shorthand flag: 'p' in -pHunter2"), Code: "usage"})
	events := c.all()
	if len(events) != 2 {
		t.Fatalf("sent %d events, want 2", len(events))
	}
	if got := events[0].Exception[0].Value; got != "page action failed: TimeoutError" {
		t.Errorf("page action value %q", got)
	}
	if got := events[1].Exception[0].Value; got != "unknown shorthand flag" {
		t.Errorf("usage value %q", got)
	}
	for _, e := range events {
		if s := fmt.Sprintf("%+v", e); strings.Contains(s, "Jane") || strings.Contains(s, "Hunter2") {
			t.Errorf("event leaks input: %s", e.Exception[0].Value)
		}
	}
}
