//go:build integration

package integration

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// untarTree extracts archive into dir, keeping its folders.
func untarTree(t *testing.T, archive, dir string) {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag != tar.TypeReg || strings.Contains(header.Name, "..") {
			continue
		}
		path := filepath.Join(dir, filepath.FromSlash(header.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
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

// A Firefox profile with 10.4 MB of localStorage on three sites, written by
// Firefox: the sync names the largest sites and points to --domain, and with
// --domain the sync goes through.
func TestProfilesSyncOverTheLimitNamesTheLargestSites(t *testing.T) {
	home, profile := firefoxHome(t)
	untarTree(t, filepath.Join(getProjectRoot(), "internal", "browser", "testdata", "firefox", "large-storage.tgz"), profile)
	env := homeEnv(t, home)

	result := runCLIWithEnv(t, env, "profiles", "sync", "--browser", "firefox", "--local-profile", "default")
	requireFailure(t, result)
	for _, want := range []string{
		"over the 8 MiB sync limit",
		"http://localhost:43725 (4.2 MiB), http://127.0.0.1:43725 (3.4 MiB), http://[::1]:43725 (2.3 MiB)",
		"--domain",
	} {
		if !strings.Contains(result.Stderr, want) {
			t.Fatalf("error does not contain %q:\n%s", want, result.Stderr)
		}
	}

	created := runCLI(t, "profiles", "create", "--name", "test-profile-sync-size")
	requireSuccess(t, created)
	var target struct {
		ID string `json:"profile_id"`
	}
	if err := json.Unmarshal([]byte(created.Stdout), &target); err != nil || target.ID == "" {
		t.Fatal("profile creation returned no usable profile ID")
	}
	t.Cleanup(func() { cleanupProfile(t, target.ID) })

	synced := runCLIWithEnv(t, env, "profiles", "sync", "--profile-id", target.ID,
		"--browser", "firefox", "--local-profile", "default", "--domain", "localhost")
	requireSuccess(t, synced)
	var out struct {
		ProfileID    string `json:"profile_id"`
		LocalOrigins int    `json:"local_storage_origins"`
	}
	if err := json.Unmarshal([]byte(synced.Stdout), &out); err != nil {
		t.Fatal("sync returned invalid JSON")
	}
	if out.ProfileID != target.ID || out.LocalOrigins != 1 {
		t.Fatalf("unexpected imported state: %+v", out)
	}
}
