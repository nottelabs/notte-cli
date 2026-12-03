//go:build linux

package cmd

import (
	"os"
	"strconv"
	"strings"
)

// lookupProcess reads a process from /proc/<pid>/stat.
func lookupProcess(pid int) (processInfo, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return processInfo{}, false
	}
	info, ok := parseProcStat(string(data))
	if ok {
		if cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline"); err == nil {
			info.args = parseCmdline(cmdline)
		}
	}
	return info, ok
}

// parseCmdline splits /proc/<pid>/cmdline, arguments ending in NUL. It returns
// nil when there are none, as for a kernel thread or a process that exited.
func parseCmdline(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

// parseProcStat reads the parent, name and start time from a stat line. The
// name sits in parentheses and may itself hold spaces or parentheses, so the
// fields are counted from the last ")".
func parseProcStat(stat string) (processInfo, bool) {
	open, end := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return processInfo{}, false
	}
	fields := strings.Fields(stat[end+1:])
	// fields[0] is the state (field 3), fields[1] the parent (4) and
	// fields[19] the start time in clock ticks since boot (22).
	if len(fields) < 20 {
		return processInfo{}, false
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return processInfo{}, false
	}
	return processInfo{parent: parent, name: stat[open+1 : end], start: fields[19]}, true
}
