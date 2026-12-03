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

// shellSyntax is what the option parser needs to know about a shell's
// command line: which options take a value, and which run a command string.
type shellSyntax struct {
	shortValues  string          // single-letter options that take a value
	longValues   map[string]bool // long options that take a value
	longCommands map[string]bool // long options that run a command string
}

var (
	posixSyntax = shellSyntax{
		shortValues: "oO", // set -o / shopt -O
		longValues:  map[string]bool{"--rcfile": true, "--init-file": true, "--emulate": true},
	}
	fishSyntax = shellSyntax{
		shortValues:  "Cdofp",
		longValues:   map[string]bool{"--init-command": true, "--debug": true, "--debug-output": true, "--features": true, "--profile": true, "--profile-startup": true},
		longCommands: map[string]bool{"--command": true},
	}
	nuSyntax = shellSyntax{
		shortValues:  "Iem",
		longValues:   map[string]bool{"--config": true, "--env-config": true, "--plugin-config": true, "--include-path": true, "--log-level": true, "--log-target": true, "--execute": true, "--table-mode": true, "--plugins": true, "--error-style": true, "--experimental-options": true},
		longCommands: map[string]bool{"--commands": true},
	}
	cshSyntax = shellSyntax{}
)

// shells run a command given with -c, a script or an interactive session.
// Only the first passes a command on without identifying a caller.
var shells = map[string]*shellSyntax{
	"sh": &posixSyntax, "bash": &posixSyntax, "zsh": &posixSyntax, "dash": &posixSyntax,
	"ksh": &posixSyntax, "mksh": &posixSyntax, "fish": &fishSyntax, "nu": &nuSyntax,
	"tcsh": &cshSyntax, "csh": &cshSyntax, "pwsh": nil, // pwsh has its own parameters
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
// a shell running a command string. A shell whose arguments cannot be read
// counts as one too, as the safer guess for an agent's shells.
func isRelay(info processInfo) bool {
	name := processName(info.name)
	if wrappers[name] {
		return true
	}
	syntax, isShell := shells[name]
	if !isShell {
		return false
	}
	if info.args == nil {
		return true
	}
	if syntax == nil {
		return pwshRunsCommand(info.args)
	}
	return syntax.runsCommand(info.args)
}

// runsCommand reports whether shell arguments (argv, program first) run a
// command string: -c among the options, alone or clustered as in "bash -lc",
// or a long option such as fish's --command. Options that take a value skip
// it, so it is not read as the script. Options end at "--" or the first
// operand, a script or the command string itself.
func (s *shellSyntax) runsCommand(args []string) bool {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "" || arg == "--" || arg == "-" || arg == "+" || (arg[0] != '-' && arg[0] != '+') {
			return false
		}
		if strings.HasPrefix(arg, "--") {
			name, _, inline := strings.Cut(arg, "=")
			if s.longCommands[name] {
				return true
			}
			if s.longValues[name] && !inline {
				i++
			}
			continue
		}
		// A cluster of single-letter options, such as "-eo" or "+O".
		for j := 1; j < len(arg); j++ {
			if arg[0] == '-' && arg[j] == 'c' {
				return true
			}
			if strings.IndexByte(s.shortValues, arg[j]) >= 0 {
				if j == len(arg)-1 {
					i++ // the value is the next argument
				}
				break // or the rest of this one
			}
		}
	}
	return false
}

// PowerShell parameters are case-insensitive and may be abbreviated; these
// are the documented names and aliases.
var (
	pwshCommands = map[string]bool{"c": true, "command": true, "commandwithargs": true, "cwa": true, "e": true, "ec": true, "encodedcommand": true}
	pwshFiles    = map[string]bool{"f": true, "file": true}
	pwshValues   = map[string]bool{
		"ex": true, "ep": true, "executionpolicy": true, "wd": true, "workingdirectory": true,
		"o": true, "of": true, "outputformat": true, "inp": true, "if": true, "inputformat": true,
		"config": true, "configurationname": true, "configurationfile": true, "settingsfile": true,
		"w": true, "windowstyle": true, "custompipename": true, "ea": true, "encodedarguments": true,
	}
)

// pwshRunsCommand is runsCommand for PowerShell, where a script comes with
// -File or as the first operand.
func pwshRunsCommand(args []string) bool {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return false
		}
		name, _, inline := strings.Cut(strings.ToLower(strings.TrimLeft(arg, "-")), ":")
		switch {
		case pwshCommands[name]:
			return true
		case pwshFiles[name]:
			return false
		case pwshValues[name] && !inline:
			i++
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
