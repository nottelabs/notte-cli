// Package childproc starts the programs the CLI runs on the user's behalf.
//
// Every program the CLI starts goes through Command, so none of them sees the
// CLI's own credentials: a helper tool needs the user's PATH, HOME, proxy and
// terminal settings, never their Notte API key. A test in this package fails
// when code outside it calls exec.Command or exec.CommandContext directly.
package childproc

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// credentialWords mark a NOTTE_ variable as a credential: NOTTE_API_KEY,
// NOTTE_API_KEY_FILE, NOTTE_TAILNET_OAUTH_CLIENT_SECRET, and any later one
// named the same way.
var credentialWords = []string{"KEY", "SECRET", "TOKEN", "PASSWORD", "CREDENTIAL"}

// IsCredential reports whether the environment variable name holds one of the
// CLI's credentials (or the path of one). Names compare case-insensitively, as
// Windows does.
func IsCredential(name string) bool {
	upper := strings.ToUpper(name)
	if !strings.HasPrefix(upper, "NOTTE_") {
		return false
	}
	for _, word := range credentialWords {
		if strings.Contains(upper, word) {
			return true
		}
	}
	return false
}

// Env returns environ without the CLI's credentials. The other variables pass
// through unchanged, in order.
func Env(environ []string) []string {
	env := make([]string, 0, len(environ))
	for _, kv := range environ {
		// Windows keeps per-drive directories in entries such as "=C:=C:\dir":
		// the name is everything up to the first "=" after the first byte.
		name, _, _ := strings.Cut(kv[min(1, len(kv)):], "=")
		if len(kv) > 0 {
			name = kv[:1] + name
		}
		if IsCredential(name) {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// Command is exec.CommandContext with the environment from Env. Callers that
// add variables append to the returned command's Env.
func Command(ctx context.Context, name string, arg ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, arg...)
	cmd.Env = Env(os.Environ())
	return cmd
}
