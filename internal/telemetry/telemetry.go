//go:build !js

// Package telemetry reports failed commands and panics of release builds to
// Sentry. Nothing runs on a successful command: the Sentry client is created
// only when a command fails. A build without a DSN (every dev build), or
// NOTTE_TELEMETRY=0, or DO_NOT_TRACK=1, sends nothing.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// FlushTimeout caps how long a failed command waits for its report.
const FlushTimeout = 2 * time.Second

var (
	mu      sync.Mutex
	version string
	dsn     string
	client  *sentry.Client
	extra   = map[string]string{}
	// transport replaces the HTTP transport in tests.
	transport sentry.Transport
)

// Init records the build's version and DSN. It does no I/O.
func Init(buildVersion, buildDSN string) {
	mu.Lock()
	defer mu.Unlock()
	version, dsn, client = buildVersion, buildDSN, nil
	extra = map[string]string{}
}

// Enabled reports whether failures are sent.
func Enabled() bool {
	mu.Lock()
	d := dsn
	mu.Unlock()
	return d != "" && !optedOut(os.Getenv)
}

// SetTag adds a command-specific tag to a report this run may send. Only for
// values from a fixed set the CLI knows, such as a browser ID: never user input.
func SetTag(key, value string) {
	mu.Lock()
	defer mu.Unlock()
	extra[key] = value
}

// Report sends one failed command. Call Flush before exiting.
func Report(f Failure) {
	if f.Err == nil || errors.Is(f.Err, context.Canceled) || !Enabled() {
		return
	}
	c := sentryClient()
	if c == nil {
		return
	}
	command := commandName(f.Command)
	event := sentry.NewEvent()
	event.Level = sentry.LevelError
	event.Transaction = command
	event.Exception = []sentry.Exception{{Type: exceptionType(f.Code), Value: reportMessage(f.Err, f.Code)}}
	event.Fingerprint = fingerprint(command, f.Err, f.Code)
	event.Tags = tags(f, Kind(f.Err, f.Code), extraTags())
	event.User = sentry.User{ID: installID()}
	c.CaptureEvent(event, nil, nil)
}

// ReportPanic sends a recovered panic with the stack where it was raised. Call
// it from the deferred function that recovered, then Flush and re-panic.
func ReportPanic(value any, cmd *cobra.Command, output string) {
	if !Enabled() {
		return
	}
	stack := sentry.NewStacktrace()
	c := sentryClient()
	if c == nil {
		return
	}
	event := sentry.NewEvent()
	event.Level = sentry.LevelFatal
	event.Transaction = commandName(cmd)
	event.Exception = []sentry.Exception{{Type: "panic", Value: fmt.Sprint(value), Stacktrace: stack}}
	event.Tags = tags(Failure{Command: cmd, Code: "panic", Output: output}, KindBug, extraTags())
	event.User = sentry.User{ID: installID()}
	c.CaptureEvent(event, nil, nil)
}

// Flush waits up to FlushTimeout for reports to be sent. Offline or blocked,
// they are dropped.
func Flush() {
	mu.Lock()
	c := client
	mu.Unlock()
	if c != nil {
		c.Flush(FlushTimeout)
	}
}

// PrintNotice tells a person at a terminal, once, that failures are reported
// and how to turn it off. Scripts and agents (no terminal) are not interrupted.
func PrintNotice(stderr *os.File) {
	if !Enabled() || !term.IsTerminal(int(stderr.Fd())) {
		return
	}
	s := loadState()
	if s.NoticeShown {
		return
	}
	writeNotice(stderr)
	s.NoticeShown = true
	saveState(s)
}

func writeNotice(w io.Writer) {
	_, _ = fmt.Fprintf(w, "notte reports errors and crashes to help fix them: the command, flag names and error,\n"+
		"never flag values, file paths, URLs, browser data or keys. Turn it off with %s=0.\n"+
		"Details: https://github.com/nottelabs/notte-cli#telemetry\n\n", EnvTelemetry)
}

func exceptionType(code string) string {
	if code == "" {
		return "error"
	}
	return code
}

func extraTags() map[string]string {
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string]string, len(extra))
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// sentryClient creates the client on first use, so a command that succeeds
// never pays for it.
func sentryClient() *sentry.Client {
	mu.Lock()
	defer mu.Unlock()
	if client != nil {
		return client
	}
	c, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:         dsn,
		Release:     "notte-cli@" + version,
		Environment: "prod",
		// Never the machine's hostname, which sentry-go sends by default.
		ServerName:     "notte-cli",
		SendDefaultPII: false,
		EnableTracing:  false,
		// One event per run; no outcome reports or extra buffering.
		DisableClientReports:   true,
		DisableTelemetryBuffer: true,
		// Keep the OS, arch and Go runtime contexts only: no module list and
		// no reading of source files from disk for stack frames.
		Integrations: func(defaults []sentry.Integration) []sentry.Integration {
			var keep []sentry.Integration
			for _, i := range defaults {
				if i.Name() == "Environment" {
					keep = append(keep, i)
				}
			}
			return keep
		},
		BeforeSend: func(event *sentry.Event, _ *sentry.EventHint) *sentry.Event {
			return scrubEvent(event)
		},
		Transport: transport,
	})
	if err != nil {
		return nil
	}
	client = c
	return client
}

// scrubEvent is the last step before an event leaves the machine.
func scrubEvent(event *sentry.Event) *sentry.Event {
	event.ServerName = ""
	event.Message = Scrub(event.Message)
	for i := range event.Exception {
		event.Exception[i].Value = Scrub(event.Exception[i].Value)
	}
	event.User = sentry.User{ID: event.User.ID}
	event.Request = nil
	event.Breadcrumbs = nil
	return event
}
