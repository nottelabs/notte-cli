package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Several programs can use the CLI on one machine at once: two terminals, or
// several coding agents sharing one API key. Each keeps its own current
// session, so a session one of them starts, pins or stops never changes the
// session another one is using.
//
// A caller is the nearest ancestor process that only passes a command on:
// an agent that runs every command in a new "sh -c", a terminal tab's
// interactive shell, or a shell or other interpreter running a script.
// Shells started with -c and wrappers such as env are skipped, since a new
// one runs each command. Its process ID and start time name its state
// directory, so a later process reusing the ID does not inherit it. Where the
// process table cannot be read, there is no caller and every command uses the
// machine-wide state, as before.

// callersDirName holds one state directory per caller in the config directory.
const callersDirName = "callers"

// callerStateMaxAge is how long a caller's state outlives its last change.
// Sessions stop long before; older directories belong to callers that ended.
const callerStateMaxAge = 7 * 24 * time.Hour

// maxCallerDepth bounds the walk up the process tree.
const maxCallerDepth = 32

// shells run a command given with -c, a script or an interactive session.
// Only the first passes a command on without identifying a caller.
var shells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true,
	"ksh": true, "mksh": true, "tcsh": true, "csh": true, "nu": true,
	"pwsh": true,
}

// wrappers only run the command they are given, so they never identify a
// caller.
var wrappers = map[string]bool{
	"env": true, "timeout": true, "nohup": true, "nice": true, "time": true,
	"xargs": true, "stdbuf": true, "caffeinate": true,
}

// processInfo describes one process: its parent, its command name, when it
// started and its arguments (nil when they cannot be read).
type processInfo struct {
	parent int
	name   string
	start  string
	args   []string
}

// isRelay reports whether a process only passes a command on: a wrapper, or
// a shell running a command given with -c. A shell whose arguments cannot be
// read counts as one too, as the safer guess for an agent's shells.
func isRelay(info processInfo) bool {
	name := processName(info.name)
	if wrappers[name] {
		return true
	}
	if !shells[name] {
		return false
	}
	return info.args == nil || runsCommandString(info.args)
}

// runsCommandString reports whether shell arguments (argv, program first)
// hold the -c option, alone or among other single-letter options as in
// "bash -lc". Options end at "--" or the first operand, a script or the
// command string itself.
func runsCommandString(args []string) bool {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "" || arg == "--" || arg == "-" || arg == "+" || (arg[0] != '-' && arg[0] != '+'):
			return false
		case strings.HasPrefix(arg, "--"):
			continue // long option, such as --login or --norc
		case arg == "-o" || arg == "+o" || arg == "-O" || arg == "+O":
			i++ // takes the next argument as its value
		case arg[0] == '-' && strings.ContainsRune(arg[1:], 'c'):
			return true
		}
	}
	return false
}

// callerKey names the caller's state directory, or is empty when there is
// no caller. Tests replace it.
var callerKey = func() string {
	return findCaller(os.Getppid(), lookupProcess)
}

// findCaller walks up from pid past relay processes and returns the first
// other process as "<pid>-<start time>". It returns "" when the tree cannot be
// read or ends at the system's first process.
func findCaller(pid int, lookup func(int) (processInfo, bool)) string {
	for depth := 0; depth < maxCallerDepth && pid > 1; depth++ {
		info, ok := lookup(pid)
		if !ok {
			return ""
		}
		if !isRelay(info) {
			return fmt.Sprintf("%d-%s", pid, info.start)
		}
		pid = info.parent
	}
	return ""
}

// processName reduces a command name to its program: a login shell's "-zsh"
// and a path's "/bin/zsh" are both "zsh".
func processName(name string) string {
	name = strings.TrimPrefix(strings.TrimSpace(name), "-")
	return strings.ToLower(filepath.Base(name))
}

// callerStateDir returns the caller's state directory, or "" when there is no
// caller.
func callerStateDir(configDir string) string {
	key := callerKey()
	if key == "" {
		return ""
	}
	return filepath.Join(configDir, callersDirName, key)
}

// pruneCallerStates removes the state of callers that have not changed it for
// callerStateMaxAge, keeping keep.
func pruneCallerStates(configDir, keep string) {
	base := filepath.Join(configDir, callersDirName)
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-callerStateMaxAge)
	for _, entry := range entries {
		dir := filepath.Join(base, entry.Name())
		if !entry.IsDir() || dir == keep {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(dir)
		}
	}
}
