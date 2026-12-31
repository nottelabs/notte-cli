//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Without --path, `page screenshot` and `sessions replay` save into the temp
// directory, which every local user can write to. They used to use a fixed
// name there (notte-screenshot-<session>.jpg, notte-replay-<session>.mp4),
// which another user could plant as a symlink to one of the user's files and
// have overwritten. Each test plants that symlink in a temp directory of its
// own and checks the command writes a new private file instead.

// plantSymlink points name in dir at a new file outside it and returns that
// file, whose content is "victim".
func plantSymlink(t *testing.T, dir, name string) string {
	t.Helper()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("victim"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, name)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	return victim
}

// requirePrivateTempOutput checks the command's JSON names a new, non-empty,
// owner-only regular file in tmp, and that the planted symlink's target is
// unchanged.
func requirePrivateTempOutput(t *testing.T, result CLIResult, tmp, victim string) {
	t.Helper()
	requireSuccess(t, result)
	var out struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &out); err != nil || out.Path == "" {
		t.Fatalf("invalid output: %s (%v)", result.Stdout, err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "victim" {
		t.Fatalf("planted symlink was followed; its target now holds %d bytes", len(got))
	}
	if filepath.Dir(out.Path) != filepath.Clean(tmp) {
		t.Fatalf("output %q is not in the temp directory %q", out.Path, tmp)
	}
	info, err := os.Lstat(out.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("output %q is not a regular file: %v", out.Path, info.Mode())
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("output mode = %v, want 0600", info.Mode().Perm())
	}
	if info.Size() == 0 {
		t.Fatalf("output %q is empty", out.Path)
	}
}

func TestDefaultScreenshotAndReplayArePrivateTempFiles(t *testing.T) {
	sessionID := startTestSession(t)
	defer cleanupSession(t, sessionID)

	result := runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
	requireSuccess(t, result)

	t.Run("page screenshot", func(t *testing.T) {
		tmp := t.TempDir()
		victim := plantSymlink(t, tmp, "notte-screenshot-"+sessionID+".jpg")
		result := runCLIWithEnv(t, map[string]string{"TMPDIR": tmp},
			"page", "screenshot", "--session-id", sessionID)
		requirePrivateTempOutput(t, result, tmp, victim)
	})

	// The replay is only available once the session has stopped.
	result = runCLI(t, "sessions", "stop", "--session-id", sessionID)
	requireSuccess(t, result)
	time.Sleep(10 * time.Second)

	t.Run("sessions replay", func(t *testing.T) {
		tmp := t.TempDir()
		victim := plantSymlink(t, tmp, "notte-replay-"+sessionID+".mp4")
		result := runCLIWithEnvAndTimeout(t, map[string]string{"TMPDIR": tmp}, 120*time.Second,
			"sessions", "replay", "--session-id", sessionID)
		requirePrivateTempOutput(t, result, tmp, victim)
	})
}

// With --path, the name the user chose may already exist in a folder someone
// else prepared (a cloned repository, a shared job folder) as a symlink to a
// file elsewhere. Both commands replace the symlink with a new private file
// instead of writing to the file it points to.
func TestScreenshotAndReplayPathReplaceASymlink(t *testing.T) {
	sessionID := startTestSession(t)
	defer cleanupSession(t, sessionID)

	result := runCLIWithTimeout(t, 120*time.Second, "page", "goto", "https://example.com", "--session-id", sessionID)
	requireSuccess(t, result)

	t.Run("page screenshot", func(t *testing.T) {
		dir := t.TempDir()
		victim := plantSymlink(t, dir, "shot.jpg")
		result := runCLI(t, "page", "screenshot", "--session-id", sessionID, "--path", filepath.Join(dir, "shot.jpg"))
		requireReplacedOutput(t, result, filepath.Join(dir, "shot.jpg"), victim)
	})

	// The replay is only available once the session has stopped.
	result = runCLI(t, "sessions", "stop", "--session-id", sessionID)
	requireSuccess(t, result)
	time.Sleep(10 * time.Second)

	t.Run("sessions replay", func(t *testing.T) {
		dir := t.TempDir()
		victim := plantSymlink(t, dir, "replay.mp4")
		result := runCLIWithTimeout(t, 120*time.Second,
			"sessions", "replay", "--session-id", sessionID, "--path", filepath.Join(dir, "replay.mp4"))
		requireReplacedOutput(t, result, filepath.Join(dir, "replay.mp4"), victim)
	})
}

// requireReplacedOutput checks the command saved a new, non-empty, owner-only
// regular file at path, where the symlink was, and left its target unchanged.
func requireReplacedOutput(t *testing.T, result CLIResult, path, victim string) {
	t.Helper()
	requireSuccess(t, result)
	if got, _ := os.ReadFile(victim); string(got) != "victim" {
		t.Fatalf("the symlink was followed; its target now holds %d bytes", len(got))
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("output %q is not a regular file: %v", path, info.Mode())
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("output mode = %v, want 0600", info.Mode().Perm())
	}
	if info.Size() == 0 {
		t.Fatalf("output %q is empty", path)
	}
}
