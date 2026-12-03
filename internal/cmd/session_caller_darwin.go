//go:build darwin

package cmd

import (
	"bytes"
	"encoding/binary"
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
	info := processInfo{
		parent: int(proc.Eproc.Ppid),
		name:   string(name),
		start:  strconv.FormatInt(int64(start.Sec), 10) + "." + strconv.FormatInt(int64(start.Usec), 10),
	}
	if raw, err := unix.SysctlRaw("kern.procargs2", pid); err == nil {
		info.args = parseProcArgs(raw)
	}
	return info, true
}

// parseProcArgs reads the arguments from kern.procargs2: the argument count
// as a 32-bit integer, the executable's path, NUL padding, then the
// arguments, each ending in NUL. It returns nil when the buffer is short.
func parseProcArgs(raw []byte) []string {
	if len(raw) < 4 {
		return nil
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	rest := raw[4:]
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return nil
	}
	rest = rest[end:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	args := make([]string, 0, argc)
	for len(args) < argc {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			return nil
		}
		args = append(args, string(rest[:end]))
		rest = rest[end+1:]
	}
	if len(args) == 0 {
		return nil
	}
	return args
}
