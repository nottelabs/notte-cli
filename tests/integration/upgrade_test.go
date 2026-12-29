//go:build integration

package integration

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestUpgradeFollowsTheInstallScriptRedirects runs `notte upgrade` on an old
// build the way a script install would. The install script download only
// follows HTTPS redirects to the hosts it expects, so this checks that the
// redirects notte.cc answers with today still reach the script and that the
// script installs the latest release over the running binary.
func TestUpgradeFollowsTheInstallScriptRedirects(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the install script runs on macOS and Linux only")
	}
	root, err := filepath.Abs(getProjectRoot())
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()

	// Named notte, so the script replaces it, in a directory of its own.
	binDir := filepath.Join(tmp, "bin")
	bin := filepath.Join(binDir, "notte")
	build := exec.Command("go", "build", "-ldflags", "-X main.version=v0.0.1", "-o", bin, "./cmd/notte")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "upgrade")
	// No brew on PATH, so the upgrade uses the install script.
	cmd.Env = []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + tmp,
		"NOTTE_CONFIG_DIR=" + filepath.Join(tmp, "config"),
		"NOTTE_NO_UPDATE_CHECK=1",
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("notte upgrade: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Upgraded notte") {
		t.Fatalf("expected the upgrade to finish, stdout: %s\nstderr: %s", stdout.String(), stderr.String())
	}

	version, err := exec.CommandContext(ctx, bin, "version").Output()
	if err != nil {
		t.Fatalf("notte version: %v", err)
	}
	fields := strings.Fields(string(version))
	if len(fields) == 0 || strings.TrimPrefix(fields[len(fields)-1], "v") == "0.0.1" {
		t.Fatalf("the binary was not replaced: %q", version)
	}
}
