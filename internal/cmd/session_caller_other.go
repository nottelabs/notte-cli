//go:build !darwin && !linux

package cmd

// lookupProcess cannot read the process table here, so there is no caller
// and every command uses the machine-wide state.
func lookupProcess(int) (processInfo, bool) { return processInfo{}, false }
