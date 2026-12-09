package telemetry

import "github.com/spf13/cobra"

// EnvTelemetry turns error reporting off when set to 0.
const EnvTelemetry = "NOTTE_TELEMETRY"

// Failure is one failed command, as Execute saw it.
type Failure struct {
	Err error
	// Command is the command that ran (cobra's ExecuteC), nil if unknown.
	Command *cobra.Command
	// Code is the CLI's error code, the "code" of a JSON error.
	Code string
	// Output is the output mode, text or json.
	Output string
}
