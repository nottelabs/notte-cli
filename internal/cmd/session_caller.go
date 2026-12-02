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
// A caller is the nearest ancestor process that is not a shell or a command
// wrapper: an agent that runs every command in a new shell, a terminal tab's
// login process, or a script's interpreter. Its process ID and start time
// name its state directory, so a later process reusing the ID does not
// inherit it. Where the process table cannot be read, there is no caller and
// every command uses the machine-wide state, as before.

// callersDirName holds one state directory per caller in the config directory.
const callersDirName = "callers"

// callerStateMaxAge is how long a caller's state outlives its last change.
// Sessions stop long before; older directories belong to callers that ended.
const callerStateMaxAge = 7 * 24 * time.Hour

// maxCallerDepth bounds the walk up the process tree.
const maxCallerDepth = 32

// relayProcesses only pass a command on, so they do not identify a caller:
// shells (an agent may start a new one for every command) and wrappers.
var relayProcesses = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true,
	"ksh": true, "mksh": true, "tcsh": true, "csh": true, "nu": true,
	"pwsh": true, "env": true, "timeout": true, "nohup": true, "nice": true,
	"time": true, "xargs": true, "stdbuf": true, "caffeinate": true,
}

// processInfo describes one process: its parent, its command name and when
// it started.
type processInfo struct {
	parent int
	name   string
	start  string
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
		if !relayProcesses[processName(info.name)] {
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
