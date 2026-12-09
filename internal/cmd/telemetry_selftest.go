//go:build telemetry_selftest

package cmd

import "github.com/spf13/cobra"

// Only in binaries built with -tags telemetry_selftest (the integration tests):
// a command that panics, to check that a crash is reported once and still
// exits as a panic does.
func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:    "telemetry-selftest-panic",
		Hidden: true,
		RunE: func(*cobra.Command, []string) error {
			var profiles []string
			_ = profiles[len(profiles)+1]
			return nil
		},
	})
}
