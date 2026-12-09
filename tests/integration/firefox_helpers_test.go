//go:build integration

package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// firefoxHome lays out a home directory with one Firefox profile named
// "default" and returns the home and the profile directory.
func firefoxHome(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	var root string
	switch runtime.GOOS {
	case "darwin":
		root = filepath.Join(home, "Library", "Application Support", "Firefox")
	case "linux":
		root = filepath.Join(home, ".mozilla", "firefox")
	default:
		t.Skip("Firefox profile sync is supported on macOS and Linux only")
	}
	profile := filepath.Join(root, "Profiles", "abcd1234.default")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	ini := "[Profile0]\nName=default\nIsRelative=1\nPath=Profiles/abcd1234.default\nDefault=1\n"
	if err := os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, profile
}

// homeEnv points the CLI at home for browser files and keeps Go's caches.
func homeEnv(t *testing.T, home string) map[string]string {
	t.Helper()
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config")}
	for _, name := range []string{"GOPATH", "GOCACHE", "GOMODCACHE"} {
		out, err := exec.Command("go", "env", name).Output()
		if err != nil {
			t.Fatal(err)
		}
		env[name] = strings.TrimSpace(string(out))
	}
	return env
}
