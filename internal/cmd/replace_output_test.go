package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/testutil"
)

// plantedOutput makes name in a folder of its own a symlink to a file outside
// it, as a cloned repository or a shared job folder could hold, and returns
// the symlink and the file it points to.
func plantedOutput(t *testing.T, name string) (string, string) {
	t.Helper()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("victim"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), name)
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	return link, victim
}

// checkReplaced checks that path is now a private regular file holding want,
// that the symlink's target kept its content and that no temporary file is
// left next to it.
func checkReplaced(t *testing.T, path, victim, want string) {
	t.Helper()
	if got, _ := os.ReadFile(victim); string(got) != "victim" {
		t.Fatalf("the symlink was followed; its target now holds %q", got)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("%s is not a regular file: %v", path, info.Mode())
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries next to the output: %v", entries)
	}
}

func TestWriteFileReplacingReplacesASymlinkNotItsTarget(t *testing.T) {
	link, victim := plantedOutput(t, "out.bin")
	if err := writeFileReplacing(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	checkReplaced(t, link, victim, "new")
}

func TestWriteFileReplacingReplacesADanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "out.bin")
	if err := os.Symlink(filepath.Join(dir, "missing", "target"), link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	if err := writeFileReplacing(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Fatalf("the dangling symlink was followed: %v", err)
	}
	if got, _ := os.ReadFile(link); string(got) != "new" {
		t.Fatalf("content = %q", got)
	}
}

func TestWriteFileReplacingOverwritesARegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.bin")
	if err := os.WriteFile(path, []byte("old content, longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFileReplacing(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("content = %q", got)
	}
}

func TestWriteFileReplacingRemovesItsTemporaryFileWhenTheRenameFails(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "folder")
	if err := os.MkdirAll(filepath.Join(folder, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeFileReplacing(folder, []byte("x")); err == nil {
		t.Fatal("replacing a folder succeeded")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "folder" {
		t.Fatalf("entries left: %v", entries)
	}
}

func TestWriteFileReplacingRefusesANameThatIsAFolder(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{dir + "/.", dir + "/..", dir + "/sub/"} {
		if err := writeFileReplacing(name, []byte("x")); err == nil || !strings.Contains(err.Error(), "directory") {
			t.Fatalf("%s: err = %v, want a directory error", name, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("entries left: %v", entries)
	}
}

func TestRunPageScreenshotPathReplacesASymlink(t *testing.T) {
	server := setupSessionTest(t)
	link, victim := plantedOutput(t, "shot.jpg")
	server.AddResponseWithHeaders("/sessions/"+sessionIDTest+"/page/screenshot", 200, "jpeg-bytes", map[string]string{"Content-Type": "image/jpeg"})

	origFormat, origOutput := outputFormat, pageScreenshotOutput
	outputFormat, pageScreenshotOutput = "json", link
	t.Cleanup(func() { outputFormat, pageScreenshotOutput = origFormat, origOutput })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var err error
	_, _ = testutil.CaptureOutput(func() { err = runPageScreenshot(cmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	checkReplaced(t, link, victim, "jpeg-bytes")
}

func TestRunSessionReplayPathReplacesASymlink(t *testing.T) {
	server := setupSessionTest(t)
	link, victim := plantedOutput(t, "replay.mp4")
	server.AddResponseWithHeaders("/replay-video.mp4", 200, "fake-video-data", map[string]string{"Content-Type": "video/mp4"})
	server.AddResponse("/sessions/"+sessionIDTest+"/replay", 200,
		fmt.Sprintf(`{"mp4_url":"%s/replay-video.mp4","expires_at":"2099-01-01T00:00:00Z"}`, server.URL()))

	origFormat, origOutput := outputFormat, sessionReplayOutput
	outputFormat, sessionReplayOutput = "json", link
	t.Cleanup(func() { outputFormat, sessionReplayOutput = origFormat, origOutput })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var err error
	stdout, _ := testutil.CaptureOutput(func() { err = runSessionReplay(cmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil || result.Path != link {
		t.Fatalf("output = %q (%v)", stdout, err)
	}
	checkReplaced(t, link, victim, "fake-video-data")
}
