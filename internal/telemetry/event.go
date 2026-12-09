//go:build !js

package telemetry

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	apierrors "github.com/nottelabs/notte-cli/internal/errors"
)

// optedOut reports whether the user turned reporting off: NOTTE_TELEMETRY=0
// (or false, off, no), or the DO_NOT_TRACK convention.
func optedOut(getenv func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv(EnvTelemetry))) {
	case "0", "false", "off", "no":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(getenv("DO_NOT_TRACK"))) {
	case "", "0", "false":
		return false
	}
	return true
}

// commandName is the command's path without the root: "profiles sync".
func commandName(cmd *cobra.Command) string {
	if cmd == nil {
		return "(unknown)"
	}
	name := strings.TrimSpace(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()))
	if name == "" {
		return "(root)"
	}
	return name
}

// setFlags is the sorted, comma-joined names of the flags the user set.
// Never their values.
func setFlags(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	var names []string
	cmd.Flags().Visit(func(f *pflag.Flag) { names = append(names, f.Name) })
	sort.Strings(names)
	return strings.Join(names, ",")
}

// installMethod is "homebrew" for a binary under a Homebrew Cellar.
func installMethod() string {
	exe, err := os.Executable()
	if err != nil {
		return "unknown"
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if strings.Contains(filepath.ToSlash(exe), "/Cellar/") {
		return "homebrew"
	}
	return "other"
}

// fingerprint groups events into issues: the command and the API's error code
// when there is one, else the command and the message without its numbers,
// quoted names, paths or IDs.
func fingerprint(command string, err error, code string) []string {
	var apiErr *apierrors.APIError
	if errors.As(err, &apiErr) && apiErr.Code != "" {
		return []string{command, apiErr.Code}
	}
	return []string{command, normalize(reportMessage(err, code))}
}

// tags are the event's tags. extra holds command-specific ones such as the
// browser of profiles sync.
func tags(f Failure, kind string, extra map[string]string) map[string]string {
	t := map[string]string{
		"command": commandName(f.Command),
		"output":  f.Output,
		"kind":    kind,
		"os":      runtime.GOOS,
		"arch":    runtime.GOARCH,
		"install": installMethod(),
	}
	if flags := setFlags(f.Command); flags != "" {
		t["flags"] = flags
	}
	if f.Code != "" {
		t["code"] = f.Code
	}
	for k, v := range extra {
		t[k] = v
	}
	return t
}

var number = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)

// normalize is a scrubbed message with its numbers replaced too, so the same
// failure with another count, size or status groups into one issue.
func normalize(s string) string {
	return number.ReplaceAllString(Scrub(s), "<n>")
}

// reportMessage is the text a report sends for err: ReportMessage when an
// error in the chain has one, and for a usage error only its start (the
// rest echoes the command line: "unknown shorthand flag: 'p' in -pValue").
func reportMessage(err error, code string) string {
	var r Reportable
	if errors.As(err, &r) {
		return r.ReportMessage()
	}
	msg := err.Error()
	if code == "usage" {
		if head, _, ok := strings.Cut(msg, ":"); ok {
			return head
		}
	}
	return msg
}
