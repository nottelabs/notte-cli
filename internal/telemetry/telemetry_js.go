//go:build js

package telemetry

import (
	"os"

	"github.com/spf13/cobra"
)

// The WebAssembly build (the browser playground) reports nothing.

const FlushTimeout = 0

func Init(string, string)                     {}
func Enabled() bool                           { return false }
func SetTag(string, string)                   {}
func Report(Failure)                          {}
func ReportPanic(any, *cobra.Command, string) {}
func Flush()                                  {}
func PrintNotice(*os.File)                    {}
