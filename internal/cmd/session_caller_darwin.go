//go:build darwin

package cmd

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// lookupProcess reads a process from the kernel's process table.
func lookupProcess(pid int) (processInfo, bool) {
	proc, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || proc.Proc.P_pid != int32(pid) {
		return processInfo{}, false
	}
	name := proc.Proc.P_comm[:]
	for i, b := range name {
		if b == 0 {
			name = name[:i]
			break
		}
	}
	start := proc.Proc.P_starttime
	return processInfo{
		parent: int(proc.Eproc.Ppid),
		name:   string(name),
		start:  strconv.FormatInt(int64(start.Sec), 10) + "." + strconv.FormatInt(int64(start.Usec), 10),
	}, true
}
