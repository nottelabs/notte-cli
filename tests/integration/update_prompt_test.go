//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestYesDoesNotConsentToUpgrade runs a text-mode command with --yes while a
// newer release is known. --yes skips that command's confirmations; it must
// not also answer the upgrade prompt and run the installer.
func TestYesDoesNotConsentToUpgrade(t *testing.T) {
	root, err := filepath.Abs(getProjectRoot())
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()

	// Not named notte, and no brew on PATH: had the upgrade started, it would
	// stop at "is not named notte" instead of replacing anything.
	bin := filepath.Join(tmp, "notte-under-test")
	build := exec.Command("go", "build", "-ldflags", "-X main.version=v0.0.1", "-o", bin, "./cmd/notte")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	// A fresh update cache, so the background check finds v99.0.0 at once
	// without calling GitHub.
	cacheDir := filepath.Join(tmp, "config", ".notte", "cli")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cache, _ := json.Marshal(map[string]any{
		"latest_version":  "v99.0.0",
		"current_version": "v0.0.1",
		"checked_at":      time.Now().UTC(),
		"release_url":     "https://github.com/nottelabs/notte-cli/releases/tag/v99.0.0",
	})
	if err := os.WriteFile(filepath.Join(cacheDir, "update_check.json"), cache, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--yes", "sessions", "list")
	cmd.Env = []string{
		"PATH=" + tmp,
		"HOME=" + tmp,
		"NOTTE_CONFIG_DIR=" + filepath.Join(tmp, "config"),
		"NOTTE_API_KEY=" + os.Getenv("NOTTE_API_KEY"),
	}
	if apiURL := os.Getenv("NOTTE_API_URL"); apiURL != "" {
		cmd.Env = append(cmd.Env, "NOTTE_API_URL="+apiURL)
	}
	cmd.Stdin = strings.NewReader("")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("sessions list: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}

	out := stderr.String()
	if !strings.Contains(out, "Update available for Notte CLI") {
		t.Fatalf("expected the update notice, got stderr:\n%s", out)
	}
	if strings.Contains(out, "Would you like to upgrade now?") || strings.Contains(out, "Upgrading Notte CLI") {
		t.Fatalf("--yes answered the upgrade prompt, stderr:\n%s", out)
	}
}
