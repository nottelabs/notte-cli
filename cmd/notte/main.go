package main

import (
	"github.com/nottelabs/notte-cli/internal/cmd"
	"github.com/nottelabs/notte-cli/internal/telemetry"
)

// Set via ldflags
var (
	version = "dev"
	// sentryDSN is set only in release builds; empty turns reporting off.
	sentryDSN = ""
)

func main() {
	cmd.Version = version
	telemetry.Init(version, sentryDSN)
	defer func() {
		if r := recover(); r != nil {
			cmd.ReportPanic(r)
			panic(r)
		}
	}()
	cmd.Execute()
}
