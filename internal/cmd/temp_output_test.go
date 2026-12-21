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
