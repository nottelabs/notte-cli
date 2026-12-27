//go:build integration

package integration

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestChildrenGetNoCredentials runs the real `notte skill add` with every
// credential the CLI reads in its environment, and `node` and `npm` on PATH
// replaced by scripts that record the environment they were given. Neither
// may see a credential; the CLI's other settings still reach them.
func TestChildrenGetNoCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("plants shell scripts")
	}
	bin := buildCLI(t)

	tmp := t.TempDir()
	log := filepath.Join(tmp, "env.log")
	fakeBin := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	// node answers the CLI's version probe; npm fails, so nothing is installed.
	scripts := map[string]string{
		"node": "#!/bin/sh\necho '--- node' >> '" + log + "'\nenv >> '" + log + "'\necho v22.20.0\n",
		"npm":  "#!/bin/sh\necho '--- npm' >> '" + log + "'\nenv >> '" + log + "'\nexit 1\n",
	}
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(fakeBin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}

	token := strings.Repeat("a", 64) + "_" + strings.Repeat("b", 64)
	credentials := map[string]string{
		"NOTTE_API_KEY":                     os.Getenv("NOTTE_API_KEY"),
		"NOTTE_API_KEY_FILE":                filepath.Join(tmp, "key"),
		"NOTTE_TAILNET_OAUTH_CLIENT_SECRET": "tskey-client-secret",
		"AAC_TOKEN":                         token,
		"aac_token":                         token,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--yes", "skill", "add")
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(),
		"PATH="+fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"HOME="+home,
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"NOTTE_NO_UPDATE_CHECK=1",
		"NOTTE_REQUEST_ORIGIN=child-env-test",
		"CI=1",
	)
	for name, value := range credentials {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err == nil {
		t.Fatalf("skill add succeeded with an npm that always fails:\n%s", out.String())
	}

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the CLI started neither node nor npm: %v\n%s", err, out.String())
	}
	env := string(data)
	for _, child := range []string{"--- node", "--- npm"} {
		if !strings.Contains(env, child+"\n") {
			t.Errorf("%s did not run\n%s", strings.TrimPrefix(child, "--- "), out.String())
		}
	}
	for _, line := range strings.Split(env, "\n") {
		name, _, _ := strings.Cut(line, "=")
		if _, isCredential := credentials[name]; isCredential {
			t.Errorf("a child got %s", name)
		}
	}
	if !strings.Contains(env, "\nNOTTE_REQUEST_ORIGIN=child-env-test\n") {
		t.Errorf("the children lost NOTTE_REQUEST_ORIGIN, which is not a credential")
	}
}
