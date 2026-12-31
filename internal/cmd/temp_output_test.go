package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/testutil"
)

// plantTempSymlink points the name the CLI used to write to in the temp
// directory at a file another user would want overwritten, and returns that
// file.
func plantTempSymlink(t *testing.T, tmp, name string) string {
	t.Helper()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("victim"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(tmp, name)); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	return victim
}

// checkPrivateTempOutput checks that the command wrote a new private file in
// tmp, and left the planted symlink's target alone.
func checkPrivateTempOutput(t *testing.T, stdout, tmp, victim, want string) {
	t.Helper()
	var result struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid output %q: %v", stdout, err)
	}
	if filepath.Dir(result.Path) != filepath.Clean(tmp) {
		t.Fatalf("output %q is not in the temp directory %q", result.Path, tmp)
	}
	info, err := os.Lstat(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("output %q is not a regular file: %v", result.Path, info.Mode())
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("output mode = %v, want 0600", info.Mode().Perm())
	}
	if got, _ := os.ReadFile(result.Path); string(got) != want {
		t.Fatalf("output content = %q", got)
	}
	if got, _ := os.ReadFile(victim); string(got) != "victim" {
		t.Fatalf("planted symlink was followed: %q", got)
	}
}

func setPrivateTempDir(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	if os.TempDir() != tmp {
		t.Skipf("cannot redirect the temp directory here: %s", os.TempDir())
	}
	return tmp
}

func TestRunPageScreenshotDefaultIsPrivateTempFile(t *testing.T) {
	server := setupSessionTest(t)
	tmp := setPrivateTempDir(t)
	victim := plantTempSymlink(t, tmp, fmt.Sprintf("notte-screenshot-%s.jpg", sessionIDTest))
	server.AddResponseWithHeaders("/sessions/"+sessionIDTest+"/page/screenshot", 200, "jpeg-bytes", map[string]string{"Content-Type": "image/jpeg"})

	origFormat, origOutput := outputFormat, pageScreenshotOutput
	outputFormat, pageScreenshotOutput = "json", ""
	t.Cleanup(func() { outputFormat, pageScreenshotOutput = origFormat, origOutput })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var err error
	stdout, _ := testutil.CaptureOutput(func() { err = runPageScreenshot(cmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	checkPrivateTempOutput(t, stdout, tmp, victim, "jpeg-bytes")
}

func TestRunSessionReplayDefaultIsPrivateTempFile(t *testing.T) {
	server := setupSessionTest(t)
	tmp := setPrivateTempDir(t)
	victim := plantTempSymlink(t, tmp, fmt.Sprintf("notte-replay-%s.mp4", sessionIDTest))
	server.AddResponseWithHeaders("/replay-video.mp4", 200, "fake-video-data", map[string]string{"Content-Type": "video/mp4"})
	server.AddResponse("/sessions/"+sessionIDTest+"/replay", 200,
		fmt.Sprintf(`{"mp4_url":"%s/replay-video.mp4","expires_at":"2099-01-01T00:00:00Z"}`, server.URL()))

	origFormat, origOutput := outputFormat, sessionReplayOutput
	outputFormat, sessionReplayOutput = "json", ""
	t.Cleanup(func() { outputFormat, sessionReplayOutput = origFormat, origOutput })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var err error
	stdout, _ := testutil.CaptureOutput(func() { err = runSessionReplay(cmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	checkPrivateTempOutput(t, stdout, tmp, victim, "fake-video-data")
}

// With --path, the screenshot and the replay go where the user asked, still
// readable by the user only: they show what the session displayed. A file
// already there is replaced and made private too.
func TestRunPageScreenshotPathIsPrivate(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%v", existing), func(t *testing.T) {
			server := setupSessionTest(t)
			server.AddResponseWithHeaders("/sessions/"+sessionIDTest+"/page/screenshot", 200, "jpeg-bytes", map[string]string{"Content-Type": "image/jpeg"})
			target := filepath.Join(t.TempDir(), "shot.jpg")
			if existing {
				writeReadableFile(t, target)
			}

			origFormat, origOutput := outputFormat, pageScreenshotOutput
			outputFormat, pageScreenshotOutput = "json", target
			t.Cleanup(func() { outputFormat, pageScreenshotOutput = origFormat, origOutput })

			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			var err error
			_, _ = testutil.CaptureOutput(func() { err = runPageScreenshot(cmd, nil) })
			if err != nil {
				t.Fatal(err)
			}
			checkPrivateFile(t, target, "jpeg-bytes")
		})
	}
}

func TestRunSessionReplayPathIsPrivate(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%v", existing), func(t *testing.T) {
			server := setupSessionTest(t)
			server.AddResponseWithHeaders("/replay-video.mp4", 200, "fake-video-data", map[string]string{"Content-Type": "video/mp4"})
			server.AddResponse("/sessions/"+sessionIDTest+"/replay", 200,
				fmt.Sprintf(`{"mp4_url":"%s/replay-video.mp4","expires_at":"2099-01-01T00:00:00Z"}`, server.URL()))
			target := filepath.Join(t.TempDir(), "replay.mp4")
			if existing {
				writeReadableFile(t, target)
			}

			origFormat, origOutput := outputFormat, sessionReplayOutput
			outputFormat, sessionReplayOutput = "json", target
			t.Cleanup(func() { outputFormat, sessionReplayOutput = origFormat, origOutput })

			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			var err error
			_, _ = testutil.CaptureOutput(func() { err = runSessionReplay(cmd, nil) })
			if err != nil {
				t.Fatal(err)
			}
			checkPrivateFile(t, target, "fake-video-data")
		})
	}
}

// writeReadableFile leaves a file at path that every local user can read,
// with more bytes than the command writes.
func writeReadableFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("an older, longer file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
}

func checkPrivateFile(t *testing.T, path, want string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
}

// A file the user may write but not make private (another user's) is refused
// and keeps its content: it is emptied only after the mode change.
func TestWritePrivateFileKeepsAFileItCannotMakePrivate(t *testing.T) {
	target := filepath.Join(t.TempDir(), "replay.mp4")
	if err := os.WriteFile(target, []byte("old replay"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := chmodPrivate
	chmodPrivate = func(*os.File) error { return os.ErrPermission }
	t.Cleanup(func() { chmodPrivate = orig })

	if err := writePrivateFile(target, []byte("new")); err == nil {
		t.Fatal("expected an error")
	}
	if got, _ := os.ReadFile(target); string(got) != "old replay" {
		t.Fatalf("content = %q, want the old replay", got)
	}
}
