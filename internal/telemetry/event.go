//go:build !js

package telemetry

import (
	"errors"
	"io/fs"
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
// when there is one that looks like a code, else the command and the message without its numbers,
// quoted names, paths or IDs.
func fingerprint(command string, err error, message string) []string {
	var apiErr *apierrors.APIError
	if errors.As(err, &apiErr) && apiErr.ReportCode() != "" {
		return []string{command, apiErr.ReportCode()}
	}
	return []string{command, normalize(message)}
}

// tags are the event's tags. extra holds command-specific ones such as the
// browser of profiles sync.
func tags(f Failure, kind string, extra map[string]string) map[string]string {
	t := map[string]string{
		"command": commandName(f.Command),
		"output":  outputMode(f.Output),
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

// reportMessage is the text a report sends for a failure: ReportMessage when
// an error in the chain has one, and for a usage error only its start (the
// rest echoes the command line: "unknown shorthand flag: 'p' in -pValue").
// Every value the user typed (flag values, arguments) and every path an OS
// error names is cut out, whatever it looks like.
func reportMessage(f Failure) string {
	var r Reportable
	if errors.As(f.Err, &r) {
		return r.ReportMessage()
	}
	msg := f.Err.Error()
	if f.Code == "usage" {
		if head, _, ok := strings.Cut(msg, ":"); ok {
			msg = head
		}
	}
	return removeValues(msg, append(errorPaths(f.Err), typedValues(f.Command)...))
}

// typedValues are the values of the flags set and the positional arguments.
func typedValues(cmd *cobra.Command) []string {
	if cmd == nil {
		return nil
	}
	var values []string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		switch {
		case f.Value.Type() == "bool":
		case f.Name == "output": // reported as the mode, json or text
		default:
			if slice, ok := f.Value.(pflag.SliceValue); ok {
				values = append(values, slice.GetSlice()...)
			} else {
				values = append(values, f.Value.String())
			}
		}
	})
	return append(values, cmd.Flags().Args()...)
}

// errorPaths are the paths the OS errors in err's chain name.
func errorPaths(err error) []string {
	var paths []string
	var visit func(error)
	visit = func(e error) {
		for e != nil {
			switch t := e.(type) {
			case *fs.PathError:
				paths = append(paths, t.Path)
			case *os.LinkError:
				paths = append(paths, t.Old, t.New)
			case interface{ Unwrap() []error }:
				for _, inner := range t.Unwrap() {
					visit(inner)
				}
				return
			}
			e = errors.Unwrap(e)
		}
	}
	visit(err)
	return paths
}

// removeValues replaces each value in msg by <arg>, longest first so a value
// inside another goes with it. Values under 3 characters are left: cutting
// "1" or "a" would garble the message without protecting anything.
func removeValues(msg string, values []string) string {
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) >= 3 {
			msg = strings.ReplaceAll(msg, v, "<arg>")
		}
	}
	return msg
}

// outputMode is the mode the formatter used: json, or text for anything else.
func outputMode(output string) string {
	if output == "json" {
		return "json"
	}
	return "text"
}
