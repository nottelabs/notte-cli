//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// buildNotteWithInstallScriptURL builds an old notte named notte whose upgrade
// downloads the install script from scriptURL instead of notte.cc.
func buildNotteWithInstallScriptURL(t *testing.T, scriptURL string) string {
	t.Helper()
	root, err := filepath.Abs(getProjectRoot())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "bin", "notte")
	ldflags := "-X main.version=v0.0.1 -X github.com/nottelabs/notte-cli/internal/update.installScriptURL=" + scriptURL
	build := exec.Command("go", "build", "-ldflags", ldflags, "-o", bin, "./cmd/notte")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// scriptHost serves a script that creates marker and counts its requests.
func scriptHost(t *testing.T, newServer func(http.Handler) *httptest.Server, marker string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("touch '" + marker + "'\n"))
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

// runUpgradeExpectingRefusal runs `notte upgrade` and checks that it fails with
// reason, and that the redirect target was never requested or run.
func runUpgradeExpectingRefusal(t *testing.T, bin string, env []string, reason, marker string, hits *atomic.Int32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, bin, "upgrade")
	// No brew on PATH, so the upgrade uses the install script.
	cmd.Env = append([]string{
		"PATH=/usr/bin:/bin",
		"HOME=" + home,
		"NOTTE_CONFIG_DIR=" + filepath.Join(home, "config"),
		"NOTTE_NO_UPDATE_CHECK=1",
	}, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("the redirected script ran\nstdout: %s\nstderr: %s", stdout.String(), stderr.String())
	}
	if hits.Load() != 0 {
		t.Errorf("the redirect target was requested %d times", hits.Load())
	}
	if err == nil {
		t.Fatalf("expected notte upgrade to fail\nstdout: %s\nstderr: %s", stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), reason) {
		t.Errorf("expected %q in stderr, got:\n%s", reason, stderr.String())
	}
}

// TestUpgradeRefusesInstallScriptRedirectToAnotherHost points the upgrade at
// a local server that redirects the install script to another host.
func TestUpgradeRefusesInstallScriptRedirectToAnotherHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the install script runs on macOS and Linux only")
	}
	marker := filepath.Join(t.TempDir(), "ran")
	other, hits := scriptHost(t, httptest.NewServer, marker)
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/install.sh", http.StatusFound)
	}))
	defer start.Close()

	bin := buildNotteWithInstallScriptURL(t, start.URL+"/install-cli.sh")
	runUpgradeExpectingRefusal(t, bin, nil, "unexpected host", marker, hits)
}

// TestUpgradeRefusesInstallScriptDowngradeRedirect points the upgrade at a
// local HTTPS server that redirects the install script to plain HTTP. The
// binary trusts the test server's certificate through SSL_CERT_FILE, which Go
// reads on Linux only.
func TestUpgradeRefusesInstallScriptDowngradeRedirect(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SSL_CERT_FILE sets the trusted certificates on Linux only")
	}
	marker := filepath.Join(t.TempDir(), "ran")
	plain, hits := scriptHost(t, httptest.NewServer, marker)
	start := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/install.sh", http.StatusFound)
	}))
	defer start.Close()
	certFile := filepath.Join(t.TempDir(), "cert.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: start.Certificate().Raw})
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	bin := buildNotteWithInstallScriptURL(t, start.URL+"/install-cli.sh")
	runUpgradeExpectingRefusal(t, bin, []string{"SSL_CERT_FILE=" + certFile}, "insecure URL", marker, hits)
}
