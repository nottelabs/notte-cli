package cmd

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/config"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

func lookupIn(table map[int]processInfo) func(int) (processInfo, bool) {
	return func(pid int) (processInfo, bool) {
		info, ok := table[pid]
		return info, ok
	}
}

func TestFindCaller(t *testing.T) {
	table := map[int]processInfo{
		// An agent runs each command in a new login shell, through env.
		500: {parent: 400, name: "zsh", start: "5", args: []string{"/bin/zsh", "-c", "notte page goto x"}},
		400: {parent: 300, name: "/usr/bin/env", start: "4", args: []string{"env", "FOO=1", "bash", "-lc", "zsh -c ..."}},
		300: {parent: 200, name: "bash", start: "3", args: []string{"bash", "--norc", "-o", "pipefail", "-lc", "env ..."}},
		200: {parent: 1, name: "claude", start: "2", args: []string{"claude"}},
		// Only shells running commands up to the first process.
		60: {parent: 1, name: "sh", start: "6", args: []string{"sh", "-c", "notte"}},
		// The tree cannot be read further.
		70: {parent: 71, name: "zsh", start: "7", args: []string{"zsh", "-c", "notte"}},
		// Arguments that cannot be read: the shell is skipped as before.
		80: {parent: 200, name: "bash", start: "8"},
	}
	for _, tc := range []struct {
		pid  int
		want string
	}{
		{500, "200-2"},
		{200, "200-2"},
		{60, ""},
		{70, ""},
		{80, "200-2"},
		{1, ""},
	} {
		if got := findCaller(tc.pid, lookupIn(table)); got != tc.want {
			t.Errorf("findCaller(%d) = %q, want %q", tc.pid, got, tc.want)
		}
	}
}

// Two scripts started by one program, and two terminal tabs whose shells one
// terminal starts, are separate callers. Commands they run through "sh -c"
// still belong to them.
func TestFindCaller_ShellCallersUnderOneParent(t *testing.T) {
	table := map[int]processInfo{
		100: {parent: 1, name: "Terminal", start: "1", args: []string{"Terminal"}},
		// Two tabs: interactive login shells under the same terminal.
		110: {parent: 100, name: "zsh", start: "11", args: []string{"-zsh"}},
		120: {parent: 100, name: "zsh", start: "12", args: []string{"-zsh"}},
		// Two scripts started from the first tab.
		130: {parent: 110, name: "bash", start: "13", args: []string{"bash", "./first.sh"}},
		140: {parent: 110, name: "bash", start: "14", args: []string{"/bin/bash", "-e", "./second.sh"}},
		// The second script runs notte through sh -c.
		150: {parent: 140, name: "sh", start: "15", args: []string{"sh", "-c", "notte page goto x"}},
	}
	lookup := lookupIn(table)
	tab1, tab2 := findCaller(110, lookup), findCaller(120, lookup)
	script1, script2 := findCaller(130, lookup), findCaller(150, lookup)
	if tab1 != "110-11" || tab2 != "120-12" {
		t.Errorf("terminal tabs resolve to %q and %q, want their own shells", tab1, tab2)
	}
	if script1 != "130-13" || script2 != "140-14" {
		t.Errorf("scripts resolve to %q and %q, want their own interpreters", script1, script2)
	}
}

// A shell running a command string passes it on; one running a script or an
// interactive session is a caller. Options that take a value must not be read
// as the script.
func TestIsRelay_ShellArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		// Command strings.
		{[]string{"sh", "-c", "notte"}, true},
		{[]string{"bash", "-lc", "notte"}, true},
		{[]string{"bash", "-cl", "notte"}, true},
		{[]string{"zsh", "-c", "-l", "notte"}, true},
		{[]string{"bash", "--login", "-c", "notte"}, true},
		{[]string{"bash", "--rcfile", "/dev/null", "-c", "notte sessions start; other_work"}, true},
		{[]string{"bash", "--init-file", "/tmp/init", "-ic", "notte"}, true},
		{[]string{"bash", "--rcfile=/dev/null", "-c", "notte"}, true},
		{[]string{"bash", "-o", "pipefail", "-c", "notte"}, true},
		{[]string{"bash", "-eo", "pipefail", "-c", "notte"}, true},
		{[]string{"bash", "-euxo", "pipefail", "-c", "notte"}, true},
		{[]string{"bash", "-O", "extglob", "+O", "nullglob", "-c", "notte"}, true},
		{[]string{"bash", "+o", "history", "-c", "notte"}, true},
		{[]string{"zsh", "--emulate", "sh", "-c", "notte"}, true},
		{[]string{"zsh", "-o", "errexit", "--no-rcs", "-c", "notte"}, true},
		{[]string{"dash", "-e", "-c", "notte"}, true},
		{[]string{"fish", "--init-command", "set x 1", "-c", "notte"}, true},
		{[]string{"fish", "-C", "set x 1", "--command", "notte"}, true},
		{[]string{"fish", "--command=notte"}, true},
		{[]string{"nu", "--config", "c.nu", "-c", "notte"}, true},
		{[]string{"nu", "--commands", "notte"}, true},
		{[]string{"tcsh", "-f", "-c", "notte"}, true},
		{[]string{"pwsh", "-NoProfile", "-Command", "notte"}, true},
		{[]string{"pwsh", "-ExecutionPolicy", "Bypass", "-c", "notte"}, true},
		{[]string{"pwsh", "-NonInteractive", "-EncodedCommand", "bgBvAHQAdABlAA=="}, true},
		{[]string{"pwsh", "-nop", "-noni", "-com", "notte"}, true},
		{[]string{"pwsh", "-enc", "bgBvAHQAdABlAA=="}, true},
		{[]string{"pwsh", "-exec", "Bypass", "-ou", "Text", "-wo", "/tmp", "-c", "notte"}, true},
		{[]string{"pwsh", "-cwa", "notte"}, true},
		// bash, sh and dash: every letter of a cluster is an option, and each
		// one that takes a value takes the next argument in turn.
		{[]string{"bash", "-oc", "pipefail", "notte"}, true},
		{[]string{"bash", "-co", "pipefail", "notte"}, true},
		{[]string{"bash", "-Oc", "extglob", "notte"}, true},
		{[]string{"bash", "-ocO", "pipefail", "extglob", "notte"}, true},
		{[]string{"bash", "-ooc", "pipefail", "errexit", "notte"}, true},
		{[]string{"bash", "-oo", "pipefail", "errexit", "-c", "notte"}, true},
		{[]string{"bash", "--rcfile", "/dev/null", "-oc", "pipefail", "notte"}, true},
		{[]string{"bash", "+oc", "pipefail", "notte"}, true},
		{[]string{"bash", "+c", "notte"}, true},
		{[]string{"sh", "-eoc", "errexit", "notte"}, true},
		{[]string{"dash", "-oc", "errexit", "notte"}, true},
		{[]string{"dash", "-co", "errexit", "notte"}, true},
		// zsh, ksh and mksh: the rest of a cluster is the value, or the next
		// argument when nothing is left.
		{[]string{"zsh", "-co", "errexit", "notte"}, true},
		{[]string{"zsh", "-opipefail", "-c", "notte"}, true},
		{[]string{"zsh", "-Oc", "notte"}, true}, // -O takes no value in zsh
		{[]string{"zsh", "+c", "notte"}, true},
		{[]string{"ksh", "-co", "errexit", "notte"}, true},
		{[]string{"ksh", "-oerrexit", "-c", "notte"}, true},
		{[]string{"ksh", "+c", "notte"}, true},
		{[]string{"mksh", "-co", "errexit", "notte"}, true},
		{[]string{"mksh", "-oerrexit", "-c", "notte"}, true},
		// Scripts and interactive shells.
		{[]string{"zsh", "-oc", "errexit", "script.sh"}, false}, // sets an option named "c"
		{[]string{"zsh", "+oc", "errexit", "script.sh"}, false},
		{[]string{"ksh", "-oc", "errexit", "script.sh"}, false},
		{[]string{"mksh", "-oc", "errexit", "script.sh"}, false},
		{[]string{"mksh", "+c", "script.sh"}, false}, // only -c runs a command in mksh
		{[]string{"tcsh", "+c", "script.sh"}, false}, // "+c" is the script
		{[]string{"bash", "-oo", "c", "errexit", "script.sh"}, false},
		{[]string{"bash", "-e", "-o", "errexit", "script.sh"}, false},
		{[]string{"bash", "script.sh", "-c"}, false}, // -c is the script's
		{[]string{"bash", "-o", "c", "script.sh"}, false},
		{[]string{"bash", "-e", "script.sh"}, false},
		{[]string{"bash", "--rcfile", "-c", "script.sh"}, false}, // "-c" is the rc file
		{[]string{"bash", "--", "-c"}, false},
		{[]string{"bash", ""}, false},
		{[]string{"-zsh"}, false},
		{[]string{"zsh", "-i"}, false},
		{[]string{"zsh", "-l", "-o", "nomatch"}, false},
		{[]string{"fish", "-C", "-c", "script.fish"}, false}, // "-c" is the init command
		{[]string{"fish", "script.fish"}, false},
		{[]string{"nu", "-e", "-c", "script.nu"}, false}, // "-c" is the command to execute first
		{[]string{"pwsh", "-NoProfile", "-NonInteractive", "-File", "script.ps1", "-c"}, false},
		{[]string{"pwsh", "-ExecutionPolicy", "-c", "script.ps1"}, false},
		{[]string{"pwsh", "script.ps1"}, false},
		{[]string{"pwsh", "-nop", "-fi", "script.ps1", "-c"}, false},
		{[]string{"pwsh", "-exec", "-c", "script.ps1"}, false}, // "-c" is the policy
		{[]string{"pwsh"}, false},
	} {
		info := processInfo{name: tc.args[0], args: tc.args}
		if got := isRelay(info); got != tc.want {
			t.Errorf("isRelay(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
	// Wrappers always pass the command on, other programs never do, and a
	// shell whose arguments cannot be read is taken for an agent's.
	for name, want := range map[string]bool{"env": true, "/usr/bin/timeout": true, "python3": false, "node": false, "bash": true} {
		if got := isRelay(processInfo{name: name}); got != want {
			t.Errorf("isRelay(%q without arguments) = %v, want %v", name, got, want)
		}
	}
}

func TestLookupProcess_ThisProcess(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the process table is only read on Linux and macOS")
	}
	info, ok := lookupProcess(os.Getpid())
	if !ok {
		t.Fatal("could not read this process")
	}
	if info.parent != os.Getppid() || info.name == "" || info.start == "" {
		t.Fatalf("unexpected process info %+v (parent should be %d)", info, os.Getppid())
	}
	if len(info.args) != len(os.Args) {
		t.Fatalf("read arguments %q, want %q", info.args, os.Args)
	}
	for i := range os.Args {
		if info.args[i] != os.Args[i] {
			t.Fatalf("read arguments %q, want %q", info.args, os.Args)
		}
	}
	if first, second := callerKey(), callerKey(); first == "" || first != second {
		t.Fatalf("caller key should be set and stable, got %q then %q", first, second)
	}
}

// asCaller makes the following commands run as the named caller, as if they
// were run by another terminal or agent on the same machine.
func asCaller(t *testing.T, key string) {
	t.Helper()
	original := callerKey
	callerKey = func() string { return key }
	t.Cleanup(func() { callerKey = original })
}

// setupCallerTest prepares a mock API and an empty config directory, with no
// session given by flag or environment.
func setupCallerTest(t *testing.T) *testutil.MockServer {
	t.Helper()
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")
	env.SetEnv("NOTTE_SESSION_ID", "")
	setupSessionFileTest(t)
	server := testutil.NewMockServer()
	t.Cleanup(server.Close)
	env.SetEnv("NOTTE_API_URL", server.URL())
	origID, origFormat := sessionID, outputFormat
	sessionID, outputFormat = "", "json"
	t.Cleanup(func() { sessionID, outputFormat = origID, origFormat })
	SetSkipConfirmation(true)
	t.Cleanup(func() { SetSkipConfirmation(false) })
	return server
}

func startAs(t *testing.T, server *testutil.MockServer, caller, id string) string {
	t.Helper()
	asCaller(t, caller)
	server.AddResponse("/sessions/start", 200, `{"session_id":"`+id+`","status":"active","created_at":"2026-01-15T10:00:00Z","last_accessed_at":"2026-01-15T10:00:00Z","idle_timeout_minutes":3}`)
	cmd := &cobra.Command{}
	cmd.Flags().BoolVar(&sessionsStartProxy, "proxy", false, "")
	cmd.SetContext(context.Background())
	var runErr error
	_, stderr := testutil.CaptureOutput(func() { runErr = runSessionsStart(cmd, nil) })
	if runErr != nil {
		t.Fatalf("start as %s: %v", caller, runErr)
	}
	return stderr
}

func stopAs(t *testing.T, server *testutil.MockServer, caller, id string) {
	t.Helper()
	asCaller(t, caller)
	server.AddResponse("/sessions/"+id+"/stop", 200, `{"session_id":"`+id+`","status":"closed"}`)
	cmd := &cobra.Command{}
	cmd.Flags().StringVar(&sessionID, "session-id", "", "")
	cmd.SetContext(context.Background())
	sessionID = ""
	var runErr error
	testutil.CaptureOutput(func() { runErr = runSessionStop(cmd, nil) })
	sessionID = ""
	if runErr != nil {
		t.Fatalf("stop as %s: %v", caller, runErr)
	}
}

func currentAs(t *testing.T, caller string) string {
	t.Helper()
	asCaller(t, caller)
	sessionID = ""
	return GetCurrentSessionID()
}

// gotoAs runs `notte page goto` without --session-id and returns the session
// it acted on.
func gotoAs(t *testing.T, server *testutil.MockServer, caller string, sessions ...string) string {
	t.Helper()
	asCaller(t, caller)
	for _, id := range sessions {
		server.AddResponse("/sessions/"+id+"/page/execute", 200, pageExecResponse())
	}
	before := map[string]int{}
	for _, id := range sessions {
		before[id] = len(server.Requests("/sessions/" + id + "/page/execute"))
	}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	sessionID = ""
	var runErr error
	testutil.CaptureOutput(func() { runErr = runPageGoto(cmd, []string{"https://example.com"}) })
	sessionID = ""
	if runErr != nil {
		t.Fatalf("page goto as %s: %v", caller, runErr)
	}
	for _, id := range sessions {
		if len(server.Requests("/sessions/"+id+"/page/execute")) > before[id] {
			return id
		}
	}
	return ""
}

// Two programs share one machine and API key; each starts a session. Each
// keeps acting on its own one.
func TestCurrentSession_TwoCallersKeepTheirOwnSession(t *testing.T) {
	server := setupCallerTest(t)

	startAs(t, server, "agent-a", "sess_a")
	if got := gotoAs(t, server, "agent-a", "sess_a", "sess_b"); got != "sess_a" {
		t.Fatalf("agent-a acted on %q before agent-b started", got)
	}
	startAs(t, server, "agent-b", "sess_b")

	if got := gotoAs(t, server, "agent-a", "sess_a", "sess_b"); got != "sess_a" {
		t.Errorf("agent-a acted on %q after agent-b started a session, want sess_a", got)
	}
	if got := gotoAs(t, server, "agent-b", "sess_a", "sess_b"); got != "sess_b" {
		t.Errorf("agent-b acted on %q, want sess_b", got)
	}
	// A program that never started or pinned a session falls back to the
	// last one started on this machine.
	if got := currentAs(t, "agent-c"); got != "sess_b" {
		t.Errorf("a new caller's current session is %q, want the fallback sess_b", got)
	}
}

// A pin survives another program starting and stopping its own session.
func TestCurrentSession_PauseLeavesAnotherCallersSessionAlone(t *testing.T) {
	setupCallerTest(t)
	expiry := time.Now().Add(time.Hour).Truncate(time.Second)
	for _, caller := range []string{"a", "b"} {
		asCaller(t, caller)
		if err := setCurrentSession("sess_" + caller); err != nil {
			t.Fatal(err)
		}
		if err := setCurrentSessionExpiry(expiry); err != nil {
			t.Fatal(err)
		}
	}

	asCaller(t, "a")
	notePausedSession("sess_a", "https://example.test/a")
	if _, err := getCurrentSessionExpiry(); err == nil {
		t.Error("the paused session's expiry should be cleared")
	}
	if viewer := getCurrentViewerURL(); viewer != "https://example.test/a" {
		t.Errorf("viewer URL of the resumed session: %q", viewer)
	}
	// The machine-wide record belongs to b, which set it last.
	_, global, err := sessionStateDirs()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := readStateFile(global, config.CurrentSessionExpiryFile); !ok {
		t.Error("b's machine-wide expiry should stay")
	}
	if viewer, _ := readStateFile(global, config.CurrentViewerURLFile); viewer != "" {
		t.Errorf("a's viewer URL was written over b's: %q", viewer)
	}
}

func TestCurrentSession_PinSurvivesOtherCallers(t *testing.T) {
	server := setupCallerTest(t)
	server.AddResponse("/sessions", 200, `{"items": [
		{"session_id": "sess_pinned", "status": "active", "created_at": "2026-01-15T10:00:00Z", "last_accessed_at": "2026-01-15T10:00:00Z", "idle_timeout_minutes": 3}]}`)

	asCaller(t, "agent-a")
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var pinErr error
	testutil.CaptureOutput(func() { pinErr = runSessionsPin(cmd, []string{"sess_pinned"}) })
	if pinErr != nil {
		t.Fatal(pinErr)
	}

	startAs(t, server, "agent-b", "sess_other")
	stopAs(t, server, "agent-b", "sess_other")
	if len(server.Requests("/sessions/sess_pinned/stop")) != 0 {
		t.Fatal("agent-b's stop reached agent-a's pinned session")
	}

	if got := currentAs(t, "agent-a"); got != "sess_pinned" {
		t.Errorf("agent-a's pinned session is %q after agent-b started and stopped one, want sess_pinned", got)
	}
	if got := currentAs(t, "agent-b"); got != "" {
		t.Errorf("agent-b stopped its session but its current session is %q", got)
	}
}

// After stopping its own session a program has none, rather than picking up
// a session another program started.
func TestCurrentSession_StopDoesNotFallBackToAnotherCallersSession(t *testing.T) {
	server := setupCallerTest(t)

	startAs(t, server, "agent-a", "sess_a")
	startAs(t, server, "agent-b", "sess_b")
	stopAs(t, server, "agent-a", "sess_a")

	if got := currentAs(t, "agent-a"); got != "" {
		t.Errorf("agent-a's current session is %q after stopping its own, want none", got)
	}
	if err := RequireSessionID(); err == nil {
		t.Error("page commands should ask for a session after it was stopped")
	}
	sessionID = ""
	if got := currentAs(t, "agent-b"); got != "sess_b" {
		t.Errorf("agent-b's current session is %q, want sess_b", got)
	}
}

// Within one program, a new start becomes current and says which session it
// replaced.
func TestCurrentSession_StartAnnouncesTheReplacedSession(t *testing.T) {
	server := setupCallerTest(t)

	startAs(t, server, "agent-a", "sess_first")
	stderr := startAs(t, server, "agent-a", "sess_second")

	if got := currentAs(t, "agent-a"); got != "sess_second" {
		t.Errorf("current session is %q, want sess_second", got)
	}
	if !strings.Contains(stderr, "in place of sess_first") || !strings.Contains(stderr, "notte sessions pin sess_first") {
		t.Errorf("the replaced session is not announced: %q", stderr)
	}

	// Another program's session is not this caller's to replace, so a first
	// start does not mention it.
	stderr = startAs(t, server, "agent-b", "sess_b")
	if strings.Contains(stderr, "in place of") {
		t.Errorf("agent-b's first start mentions another caller's session: %q", stderr)
	}
}

// Without a readable process table every command shares the machine-wide
// state, as before.
func TestCurrentSession_NoCallerUsesMachineWideState(t *testing.T) {
	server := setupCallerTest(t)

	startAs(t, server, "", "sess_one")
	startAs(t, server, "", "sess_two")
	if got := currentAs(t, ""); got != "sess_two" {
		t.Errorf("current session is %q, want sess_two", got)
	}
	configDir, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(configDir, callersDirName)); !os.IsNotExist(err) {
		t.Errorf("no caller state should be written without a caller, got %v", err)
	}
	stopAs(t, server, "", "sess_two")
	if got := currentAs(t, ""); got != "" {
		t.Errorf("current session is %q after stopping it, want none", got)
	}
}

func TestPruneCallerStates(t *testing.T) {
	configDir := t.TempDir()
	base := filepath.Join(configDir, callersDirName)
	old, recent, keep := filepath.Join(base, "1-old"), filepath.Join(base, "2-recent"), filepath.Join(base, "3-keep")
	for _, dir := range []string{old, recent, keep} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-callerStateMaxAge - time.Hour)
	for _, dir := range []string{old, keep} {
		if err := os.Chtimes(dir, past, past); err != nil {
			t.Fatal(err)
		}
	}
	pruneCallerStates(configDir, keep)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("an old caller's state should be removed")
	}
	for _, dir := range []string{recent, keep} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("%s should be kept: %v", dir, err)
		}
	}
}
