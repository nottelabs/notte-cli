//go:build integration

package integration

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A never-used Firefox profile has no cookies. Its empty cookies.sqlite, or
// the empty database Firefox writes for a new profile, used to fail the sync
// with "SQL logic error: no such table: moz_cookies".
func TestProfilesSyncFromEmptyFirefoxProfile(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"zero-byte cookies.sqlite": func(t *testing.T, path string) {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"cookies.sqlite of a new Firefox profile": func(t *testing.T, path string) {
			f, err := os.Open(filepath.Join(getProjectRoot(), "internal", "browser", "testdata", "firefox", "new-profile-cookies.sqlite.gz"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			gz, err := gzip.NewReader(f)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := io.ReadAll(gz)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, write := range cases {
		t.Run(name, func(t *testing.T) {
			home, profile := firefoxHome(t)
			write(t, filepath.Join(profile, "cookies.sqlite"))

			result := runCLIWithEnv(t, homeEnv(t, home), "profiles", "sync",
				"--browser", "firefox", "--local-profile", "default", "--domain", "example.com")
			requireFailure(t, result)
			if strings.Contains(result.Stderr, "SQL logic error") {
				t.Fatalf("the empty profile still fails on its cookie database: %s", result.Stderr)
			}
			if !strings.Contains(result.Stderr, "no cookies or web storage found") {
				t.Fatalf("unexpected error: %s", result.Stderr)
			}
		})
	}
}
