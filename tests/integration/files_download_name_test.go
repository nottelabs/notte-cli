//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// buildCLI builds the notte binary, so a test can run it in a directory of
// its choosing: `files download` without --path saves into the working
// directory.
func buildCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "notte")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/notte")
	cmd.Dir = getProjectRoot()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	return bin
}

// runCLIIn runs a built CLI in dir with JSON output.
func runCLIIn(t *testing.T, bin, dir string, args ...string) CLIResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"-o", "json", "--yes"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NOTTE_API_KEY="+os.Getenv("NOTTE_API_KEY"), "NOTTE_NO_UPDATE_CHECK=1")
	if apiURL := os.Getenv("NOTTE_API_URL"); apiURL != "" {
		cmd.Env = append(cmd.Env, "NOTTE_API_URL="+apiURL)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run failed: %v", err)
		}
		code = exitErr.ExitCode()
	}
	return CLIResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: code}
}

// Without --path, `files download` saves under the name the API sends. A
// symlink already at that name is never followed: its target stays unchanged
// both without --force (the download is refused) and with it (the symlink
// itself is replaced).
func TestFilesDownloadServerNameDoesNotFollowSymlink(t *testing.T) {
	bin := buildCLI(t)
	sessionID := startStorageSession(t)

	upload := filepath.Join(t.TempDir(), "server-named.txt")
	content := []byte("downloaded through the server-chosen name")
	if err := os.WriteFile(upload, content, 0o644); err != nil {
		t.Fatal(err)
	}
	result := runCLI(t, "files", "upload", upload, "--session-id", sessionID)
	requireSuccess(t, result)
	var uploaded struct {
		File struct {
			ID string `json:"id"`
		} `json:"file"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &uploaded); err != nil || uploaded.File.ID == "" {
		t.Fatalf("invalid upload response: %s (%v)", result.Stdout, err)
	}

	// Learn the name the API chooses by downloading into an empty directory.
	probe := t.TempDir()
	result = runCLIIn(t, bin, probe, "files", "download", uploaded.File.ID, "--session-id", sessionID)
	requireSuccess(t, result)
	var downloaded struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &downloaded); err != nil || downloaded.Path == "" {
		t.Fatalf("invalid download response: %s (%v)", result.Stdout, err)
	}
	if filepath.Base(downloaded.Path) != downloaded.Path {
		t.Fatalf("server-chosen name left the working directory: %q", downloaded.Path)
	}
	if got, err := os.ReadFile(filepath.Join(probe, downloaded.Path)); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("download content = %q (%v)", got, err)
	}

	// Plant a symlink at that name, pointing outside the directory.
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "victim")
	const original = "must not change"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, downloaded.Path)
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	assertTargetUnchanged := func(t *testing.T) {
		t.Helper()
		if got, err := os.ReadFile(target); err != nil || string(got) != original {
			t.Fatalf("symlink target was written: %q (%v)", got, err)
		}
	}

	result = runCLIIn(t, bin, dir, "files", "download", uploaded.File.ID, "--session-id", sessionID)
	requireFailure(t, result)
	if !containsString(result.Stderr+result.Stdout, "--force") {
		t.Fatalf("refusal does not mention --force: %s %s", result.Stdout, result.Stderr)
	}
	assertTargetUnchanged(t)
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was removed without --force: %v", err)
	}

	result = runCLIIn(t, bin, dir, "files", "download", uploaded.File.ID, "--session-id", sessionID, "--force")
	requireSuccess(t, result)
	assertTargetUnchanged(t)
	info, err := os.Lstat(link)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("--force did not replace the symlink with a regular file: %v", err)
	}
	if got, err := os.ReadFile(link); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("download content = %q (%v)", got, err)
	}
}

// Without --path, `files download` refuses a name the API sends unless it ends
// in a document, data, media or archive extension that no tool reads on its
// own: a Makefile, a vite.config.ts or an x_test.go is refused and nothing is
// created. The same file is saved under a name the user chooses with --path.
func TestFilesDownloadRefusesNamesToolsActOn(t *testing.T) {
	bin := buildCLI(t)
	sessionID := startStorageSession(t)

	for _, name := range []string{"Makefile", "vite.config.ts", "x_test.go"} {
		t.Run(name, func(t *testing.T) {
			upload := filepath.Join(t.TempDir(), name)
			content := []byte("planted by the server: " + name + "\n")
			if err := os.WriteFile(upload, content, 0o644); err != nil {
				t.Fatal(err)
			}
			result := runCLI(t, "files", "upload", upload, "--session-id", sessionID)
			requireSuccess(t, result)
			var uploaded struct {
				File struct {
					ID       string `json:"id"`
					Filename string `json:"filename"`
				} `json:"file"`
			}
			if err := json.Unmarshal([]byte(result.Stdout), &uploaded); err != nil || uploaded.File.ID == "" {
				t.Fatalf("invalid upload response: %s (%v)", result.Stdout, err)
			}
			if uploaded.File.Filename != name {
				t.Fatalf("the API stored the upload as %q, want %s", uploaded.File.Filename, name)
			}

			for _, force := range []bool{false, true} {
				dir := t.TempDir()
				args := []string{"files", "download", uploaded.File.ID, "--session-id", sessionID}
				if force {
					args = append(args, "--force")
				}
				result = runCLIIn(t, bin, dir, args...)
				requireFailure(t, result)
				if !containsString(result.Stderr+result.Stdout, "refusing to save") || !containsString(result.Stderr+result.Stdout, "--path") {
					t.Fatalf("refusal does not name --path: %s %s", result.Stdout, result.Stderr)
				}
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
					t.Fatalf("download left %v in the working directory (%v)", entries, err)
				}
			}

			dir := t.TempDir()
			result = runCLIIn(t, bin, dir, "files", "download", uploaded.File.ID, "--session-id", sessionID, "--path", name)
			requireSuccess(t, result)
			if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, content) {
				t.Fatalf("download content = %q (%v)", got, err)
			}
		})
	}
}

// Without --path, `files download` keeps a name the API sends when it ends in
// a kept extension (.pdf, .bin, .dat) or is already quarantined
// (nuget.config.download): the file is saved under that name with its bytes.
func TestFilesDownloadKeepsInertNames(t *testing.T) {
	bin := buildCLI(t)
	sessionID := startStorageSession(t)

	for _, name := range []string{"report.pdf", "file.bin", "dump.dat", "nuget.config.download"} {
		t.Run(name, func(t *testing.T) {
			upload := filepath.Join(t.TempDir(), name)
			content := []byte("kept under its own name: " + name + "\n")
			if err := os.WriteFile(upload, content, 0o644); err != nil {
				t.Fatal(err)
			}
			result := runCLI(t, "files", "upload", upload, "--session-id", sessionID)
			requireSuccess(t, result)
			var uploaded struct {
				File struct {
					ID string `json:"id"`
				} `json:"file"`
			}
			if err := json.Unmarshal([]byte(result.Stdout), &uploaded); err != nil || uploaded.File.ID == "" {
				t.Fatalf("invalid upload response: %s (%v)", result.Stdout, err)
			}

			dir := t.TempDir()
			result = runCLIIn(t, bin, dir, "files", "download", uploaded.File.ID, "--session-id", sessionID)
			requireSuccess(t, result)
			if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, content) {
				t.Fatalf("download content = %q (%v)", got, err)
			}
		})
	}
}
