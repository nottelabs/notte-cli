//go:build integration

package integration

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Runs the real `profiles sync --browser chrome` against a Chrome data folder
// that Chrome itself wrote (internal/browser/testdata/chrome), so on-disk
// formats are tested as Chrome produces them, not as our own writer does.
func TestProfilesSyncFromChromeWrittenProfile(t *testing.T) {
	home := t.TempDir()
	var chromeDir string
	switch runtime.GOOS {
	case "darwin":
		chromeDir = filepath.Join(home, "Library", "Application Support", "Google", "Chrome")
	case "linux":
		chromeDir = filepath.Join(home, ".config", "google-chrome")
	default:
		t.Skip("Chrome profile sync is supported on macOS and Linux only")
	}
	leveldbDir := filepath.Join(chromeDir, "Default", "Local Storage", "leveldb")
	untarFixture(t, filepath.Join(getProjectRoot(), "internal", "browser", "testdata", "chrome", "local-storage-reused-log.tgz"), leveldbDir)
	localState := `{"profile":{"info_cache":{"Default":{"name":"Fixture"}},"profiles_order":["Default"]}}`
	if err := os.WriteFile(filepath.Join(chromeDir, "Local State"), []byte(localState), 0o600); err != nil {
		t.Fatal(err)
	}

	created := runCLI(t, "profiles", "create", "--name", "test-profile-chrome-sync")
	requireSuccess(t, created)
	var profile struct {
		ID string `json:"profile_id"`
	}
	if err := json.Unmarshal([]byte(created.Stdout), &profile); err != nil || profile.ID == "" {
		t.Fatal("profile creation returned no usable profile ID")
	}
	t.Cleanup(func() { cleanupProfile(t, profile.ID) })

	// The CLI reads the browser from HOME; keep Go's caches where they are.
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config")}
	for _, name := range []string{"GOPATH", "GOCACHE", "GOMODCACHE"} {
		out, err := exec.Command("go", "env", name).Output()
		if err != nil {
			t.Fatal(err)
		}
		env[name] = strings.TrimSpace(string(out))
	}
	result := runCLIWithEnv(t, env, "profiles", "sync", "--profile-id", profile.ID,
		"--browser", "chrome", "--local-profile", "Default", "--domain", "app.test")
	requireSuccess(t, result)
	var synced struct {
		ProfileID    string `json:"profile_id"`
		LocalOrigins int    `json:"local_storage_origins"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &synced); err != nil {
		t.Fatal("sync returned invalid JSON")
	}
	if synced.ProfileID != profile.ID || synced.LocalOrigins != 1 {
		t.Fatalf("unexpected imported state counts: %+v", synced)
	}
}

func untarFixture(t *testing.T, archive, dir string) {
	t.Helper()
	file, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(gz)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		out, err := os.OpenFile(filepath.Join(dir, filepath.Base(header.Name)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, reader); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
