package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/config"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

func TestDownloadFileWithContextHonorsCancellation(t *testing.T) {
	requestStarted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		close(requestStarted)
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	outputPath := filepath.Join(t.TempDir(), "download.txt")
	result := make(chan error, 1)
	go func() {
		result <- downloadFileWithContext(ctx, server.URL, outputPath)
	}()

	select {
	case <-requestStarted:
		cancel()
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("download request did not start")
	}

	select {
	case err := <-result:
		if err == nil {
			t.Fatal("expected canceled download to fail")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("download did not stop after context cancellation")
	}

	if _, err := os.Stat(outputPath); !os.IsNotExist(err) {
		t.Fatalf("canceled download left destination file behind: %v", err)
	}
}

func TestDownloadFileWithContextPreservesDestinationOnFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
	}))
	defer server.Close()

	outputPath := filepath.Join(t.TempDir(), "download.txt")
	if err := os.WriteFile(outputPath, []byte("existing-content"), 0o644); err != nil {
		t.Fatalf("failed to create destination: %v", err)
	}

	if err := downloadFileWithContext(context.Background(), server.URL, outputPath); err == nil {
		t.Fatal("expected interrupted download to fail")
	}

	content, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("failed to read destination: %v", err)
	}
	if string(content) != "existing-content" {
		t.Fatalf("destination was modified after failed download: %q", string(content))
	}

	tempFiles, err := filepath.Glob(filepath.Join(filepath.Dir(outputPath), ".download.txt.tmp-*"))
	if err != nil {
		t.Fatalf("failed to inspect temporary files: %v", err)
	}
	if len(tempFiles) != 0 {
		t.Fatalf("temporary files were not cleaned up: %v", tempFiles)
	}
}

func TestDownloadFileWithContextPreservesDestinationSymlink(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("downloaded-content"))
	}))
	defer server.Close()

	outputDir := t.TempDir()
	targetPath := filepath.Join(outputDir, "target.txt")
	if err := os.WriteFile(targetPath, []byte("existing-content"), 0o644); err != nil {
		t.Fatalf("failed to create symlink target: %v", err)
	}
	linkPath := filepath.Join(outputDir, "download.txt")
	if err := os.Symlink(filepath.Base(targetPath), linkPath); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	if err := downloadFileWithContext(context.Background(), server.URL, linkPath); err != nil {
		t.Fatalf("unexpected download error: %v", err)
	}

	linkInfo, err := os.Lstat(linkPath)
	if err != nil {
		t.Fatalf("failed to inspect destination symlink: %v", err)
	}
	if linkInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatal("destination symlink was replaced")
	}

	content, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("failed to read symlink target: %v", err)
	}
	if string(content) != "downloaded-content" {
		t.Fatalf("symlink target was not updated: %q", string(content))
	}
}

func TestRunFilesListUploads(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	server.AddResponse("/sessions/sess_123/files", 200, `{"files":[{"id":"f1","session_id":"sess_123","filename":"a.txt","mime_type":"text/plain","size":100,"checksum":"abc","created_at":"2026-08-21T00:00:00Z","expires_at":"2026-08-22T00:00:00Z","source":"user_upload"}],"total":1,"limit":1000,"offset":0}`)

	origUploadsFlag := filesListUploadsFlag
	origFrom := filesListFrom
	origSession := sessionID
	t.Cleanup(func() {
		filesListUploadsFlag = origUploadsFlag
		filesListFrom = origFrom
		sessionID = origSession
	})
	filesListUploadsFlag = false
	filesListFrom = filesSourceUploads
	sessionID = "sess_123"

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runFilesList(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunFilesListUploadsEmpty(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	server.AddResponse("/sessions/sess_123/files", 200, `{"files":[],"total":0,"limit":1000,"offset":0}`)

	origUploadsFlag := filesListUploadsFlag
	origFrom := filesListFrom
	origSession := sessionID
	t.Cleanup(func() {
		filesListUploadsFlag = origUploadsFlag
		filesListFrom = origFrom
		sessionID = origSession
	})
	filesListUploadsFlag = true
	filesListFrom = ""
	sessionID = "sess_123"

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runFilesList(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "No files in session") {
		t.Fatalf("expected empty message, got %q", stdout)
	}
}

func TestRunFilesListDownloads(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	server.AddResponse("/sessions/sess_123/files", 200, `{"files":[{"id":"f2","session_id":"sess_123","filename":"b.txt","mime_type":"text/plain","size":200,"checksum":"abc","created_at":"2026-08-21T00:00:00Z","expires_at":"2026-08-22T00:00:00Z","source":"session_download"}],"total":1,"limit":1000,"offset":0}`)

	origDownloadsFlag := filesListDownloadsFlag
	origFrom := filesListFrom
	origSession := sessionID
	t.Cleanup(func() {
		filesListDownloadsFlag = origDownloadsFlag
		filesListFrom = origFrom
		sessionID = origSession
	})
	filesListDownloadsFlag = true
	filesListFrom = ""
	sessionID = "sess_123"

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runFilesList(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunFilesListDownloadsMissingSession(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key") // Need API key for GetClient()
	env.SetEnv("NOTTE_SESSION_ID", "")      // Clear session env var

	// Set up empty config dir (no session file)
	tmpDir := t.TempDir()
	config.SetTestConfigDir(tmpDir)
	t.Cleanup(func() { config.SetTestConfigDir("") })

	origDownloadsFlag := filesListDownloadsFlag
	origFrom := filesListFrom
	origSession := sessionID
	t.Cleanup(func() {
		filesListDownloadsFlag = origDownloadsFlag
		filesListFrom = origFrom
		sessionID = origSession
	})
	filesListDownloadsFlag = true
	filesListFrom = ""
	sessionID = ""

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runFilesList(cmd, nil)
	if err == nil {
		t.Fatal("expected error for missing session")
	}
	if !strings.Contains(err.Error(), "session ID required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunFilesUpload(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	tmpFile, err := os.CreateTemp("", "upload-*.txt")
	if err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}
	if _, err := tmpFile.WriteString("hello"); err != nil {
		t.Fatalf("failed to write temp file: %v", err)
	}
	if err := tmpFile.Close(); err != nil {
		t.Fatalf("failed to close temp file: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(tmpFile.Name()) })

	server.AddResponse("/sessions/sess_123/files", 201, `{"id":"f1","session_id":"sess_123","filename":"`+filepath.Base(tmpFile.Name())+`","mime_type":"text/plain","size":5,"checksum":"abc","created_at":"2026-08-21T00:00:00Z","expires_at":"2026-08-22T00:00:00Z","source":"user_upload"}`)
	origSession := sessionID
	sessionID = "sess_123"
	t.Cleanup(func() { sessionID = origSession })

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runFilesUpload(cmd, []string{tmpFile.Name()})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "Uploaded ") {
		t.Fatalf("expected upload message, got %q", stdout)
	}
}

func TestRunFilesUploadDirectory(t *testing.T) {
	dir := t.TempDir()
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runFilesUpload(cmd, []string{dir})
	if err == nil {
		t.Fatal("expected error for directory path")
	}
	if !strings.Contains(err.Error(), "path is a directory") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunFilesDownload(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	origSession := sessionID
	origOutput := filesDownloadOutput
	t.Cleanup(func() {
		sessionID = origSession
		filesDownloadOutput = origOutput
	})
	sessionID = "sess_123"

	outDir := t.TempDir()
	outputPath := filepath.Join(outDir, "download.txt")
	filesDownloadOutput = outputPath

	server.AddResponse("/sessions/sess_123/files/file-id", 200, "filedata")

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runFilesDownload(cmd, []string{"file-id"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	got, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("failed to read downloaded file: %v", err)
	}
	if string(got) != "filedata" {
		t.Fatalf("unexpected file content: %q", string(got))
	}
	if !strings.Contains(stdout, "Downloaded file file-id to ") {
		t.Fatalf("expected download message, got %q", stdout)
	}
}

func TestRunFilesDownloadFromUploads(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")
	env.SetEnv("NOTTE_SESSION_ID", "")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())
	server.AddResponse("/sessions/sess_123/files/upload-id", 200, "uploaded-file-data")

	origSession := sessionID
	origOutput := filesDownloadOutput
	t.Cleanup(func() {
		sessionID = origSession
		filesDownloadOutput = origOutput
	})
	sessionID = "sess_123"
	filesDownloadOutput = filepath.Join(t.TempDir(), "input.txt")

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	if err := runFilesDownload(cmd, []string{"upload-id"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := os.ReadFile(filesDownloadOutput)
	if err != nil {
		t.Fatalf("failed to read downloaded file: %v", err)
	}
	if string(got) != "uploaded-file-data" {
		t.Fatalf("unexpected file content: %q", string(got))
	}
}

func TestRunFilesDownloadMissingSession(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_SESSION_ID", "") // Clear session env var

	// Set up empty config dir (no session file)
	tmpDir := t.TempDir()
	config.SetTestConfigDir(tmpDir)
	t.Cleanup(func() { config.SetTestConfigDir("") })

	origSession := sessionID
	t.Cleanup(func() { sessionID = origSession })
	sessionID = ""

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runFilesDownload(cmd, []string{"file.txt"})
	if err == nil {
		t.Fatal("expected error for missing session")
	}
	if !strings.Contains(err.Error(), "session ID required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResolveFilesSource(t *testing.T) {
	tests := []struct {
		name      string
		from      string
		uploads   bool
		downloads bool
		want      string
		wantErr   bool
	}{
		{name: "defaults to all"},
		{name: "from uploads", from: filesSourceUploads, want: filesSourceUploads},
		{name: "from session", from: filesSourceSession, want: filesSourceSession},
		{name: "legacy uploads", uploads: true, want: filesSourceUploads},
		{name: "legacy downloads", downloads: true, want: filesSourceSession},
		{name: "invalid source", from: "local", wantErr: true},
		{name: "conflicting legacy flags", uploads: true, downloads: true, wantErr: true},
		{name: "mixed source flags", from: filesSourceUploads, downloads: true, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveFilesSource(tt.from, tt.uploads, tt.downloads)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// runServerNamedDownload downloads file-id into a fresh working directory, with
// the name the server sends in Content-Disposition and no --path.
func runServerNamedDownload(t *testing.T, disposition string, force bool, setup func(dir string)) (string, error) {
	t.Helper()
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")
	server := testutil.NewMockServer()
	t.Cleanup(server.Close)
	env.SetEnv("NOTTE_API_URL", server.URL())
	server.AddResponseWithHeaders("/sessions/sess_123/files/file-id", 200, "from-server", map[string]string{
		"Content-Type":        "application/octet-stream",
		"Content-Disposition": disposition,
	})

	origSession, origOutput, origForce, origFormat := sessionID, filesDownloadOutput, filesDownloadForce, outputFormat
	t.Cleanup(func() {
		sessionID, filesDownloadOutput, filesDownloadForce, outputFormat = origSession, origOutput, origForce, origFormat
	})
	sessionID, filesDownloadOutput, filesDownloadForce, outputFormat = "sess_123", "", force, "json"

	dir := t.TempDir()
	if setup != nil {
		setup(dir)
	}
	t.Chdir(dir)
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var err error
	testutil.CaptureOutput(func() { err = runFilesDownload(cmd, []string{"file-id"}) })
	return dir, err
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunFilesDownloadServerNameRefusesExistingFile(t *testing.T) {
	dir, err := runServerNamedDownload(t, `attachment; filename="report.csv"`, false, func(dir string) {
		_ = os.WriteFile(filepath.Join(dir, "report.csv"), []byte("mine"), 0o644)
	})
	if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("existing file was not protected: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "report.csv")); got != "mine" {
		t.Fatalf("existing file was overwritten: %q", got)
	}
}

func TestRunFilesDownloadForceOverwritesExistingFile(t *testing.T) {
	dir, err := runServerNamedDownload(t, `attachment; filename="report.csv"`, true, func(dir string) {
		_ = os.WriteFile(filepath.Join(dir, "report.csv"), []byte("old"), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "report.csv")); got != "from-server" {
		t.Fatalf("--force did not overwrite: %q", got)
	}
}

// A server-chosen name must never write through a symlink, not even with
// --force: the link is refused, or replaced, and its target left alone.
func TestRunFilesDownloadServerNameDoesNotFollowSymlink(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%v", force), func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "victim")
			if err := os.WriteFile(target, []byte("victim"), 0o644); err != nil {
				t.Fatal(err)
			}
			dir, err := runServerNamedDownload(t, `attachment; filename="link.txt"`, force, func(dir string) {
				if err := os.Symlink(target, filepath.Join(dir, "link.txt")); err != nil {
					t.Skipf("symlinks are not available: %v", err)
				}
			})
			if !force && (err == nil || !strings.Contains(err.Error(), "already exists")) {
				t.Fatalf("symlink destination was not refused: %v", err)
			}
			if force && err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, target); got != "victim" {
				t.Fatalf("download was written through the symlink: %q", got)
			}
			if force {
				info, err := os.Lstat(filepath.Join(dir, "link.txt"))
				if err != nil || info.Mode()&os.ModeSymlink != 0 {
					t.Fatalf("--force did not replace the link itself: %v %v", info, err)
				}
			}
		})
	}
}

func TestRunFilesDownloadServerNameStaysInWorkingDirectory(t *testing.T) {
	dir, err := runServerNamedDownload(t, `attachment; filename="../../escape.txt"`, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "escape.txt")); got != "from-server" {
		t.Fatalf("unexpected content: %q", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(dir)), "escape.txt")); err == nil {
		t.Fatal("download escaped the working directory")
	}
}

func TestRunFilesDownloadRejectsDotDotName(t *testing.T) {
	for _, name := range []string{"..", "../", "/", "."} {
		t.Run(name, func(t *testing.T) {
			_, err := runServerNamedDownload(t, fmt.Sprintf(`attachment; filename=%q`, name), false, nil)
			if err == nil || !strings.Contains(err.Error(), "refusing to save") {
				t.Fatalf("name %q was not refused: %v", name, err)
			}
		})
	}
}

// An explicit --path that exists is no longer overwritten silently either.
func TestRunFilesDownloadExplicitPathNeedsForce(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%v", force), func(t *testing.T) {
			env := testutil.SetupTestEnv(t)
			env.SetEnv("NOTTE_API_KEY", "test-key")
			server := testutil.NewMockServer()
			defer server.Close()
			env.SetEnv("NOTTE_API_URL", server.URL())
			server.AddResponse("/sessions/sess_123/files/file-id", 200, "filedata")
			origSession, origOutput, origForce := sessionID, filesDownloadOutput, filesDownloadForce
			t.Cleanup(func() { sessionID, filesDownloadOutput, filesDownloadForce = origSession, origOutput, origForce })
			// With --force, a symlink the user chose as --path is still written
			// through, as before.
			target := filepath.Join(t.TempDir(), "target.txt")
			_ = os.WriteFile(target, []byte("old"), 0o644)
			link := filepath.Join(t.TempDir(), "out.txt")
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlinks are not available: %v", err)
			}
			sessionID, filesDownloadOutput, filesDownloadForce = "sess_123", link, force
			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			var err error
			testutil.CaptureOutput(func() { err = runFilesDownload(cmd, []string{"file-id"}) })
			want := "old"
			if force {
				want = "filedata"
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "--force") {
				t.Fatalf("existing --path was not protected: %v", err)
			}
			if got := readFile(t, target); got != want {
				t.Fatalf("target = %q, want %q", got, want)
			}
		})
	}
}

// withoutHardLinks makes placeDownload take the path it takes on a file system
// that has no hard links, such as exFAT.
func withoutHardLinks(t *testing.T) {
	t.Helper()
	orig := linkFile
	linkFile = func(oldname, newname string) error {
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: errors.ErrUnsupported}
	}
	t.Cleanup(func() { linkFile = orig })
}

func TestPlaceDownloadWithoutHardLinksCreatesNewFile(t *testing.T) {
	withoutHardLinks(t)
	dir := t.TempDir()
	temporary := filepath.Join(dir, ".notte-download-1")
	if err := os.WriteFile(temporary, []byte("download"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "report.pdf")
	if err := placeDownload(temporary, destination, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, destination); got != "download" {
		t.Fatalf("destination = %q", got)
	}
}

// Without hard links the name is still claimed atomically: an entry that
// appears after the existence check, here a file another download finished
// first, is never replaced.
func TestPlaceDownloadWithoutHardLinksNeverReplaces(t *testing.T) {
	withoutHardLinks(t)
	dir := t.TempDir()
	temporary := filepath.Join(dir, ".notte-download-1")
	if err := os.WriteFile(temporary, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(destination, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := placeDownload(temporary, destination, false); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("placeDownload = %v, want fs.ErrExist", err)
	}
	if got := readFile(t, destination); got != "first" {
		t.Fatalf("existing file was replaced: %q", got)
	}
}

// Concurrent downloads to one name, on a file system without hard links: the
// name is claimed atomically, so exactly one wins and the others are refused.
// Checking for the name and then renaming onto it let several pass the check
// and each replace the file the previous one had just placed.
func TestPlaceDownloadWithoutHardLinksConcurrentDownloadsNeverReplace(t *testing.T) {
	withoutHardLinks(t)
	const downloads = 16
	for round := 0; round < 20; round++ {
		dir := t.TempDir()
		destination := filepath.Join(dir, "report.pdf")
		temporaries := make([]string, downloads)
		for i := range temporaries {
			temporaries[i] = filepath.Join(dir, fmt.Sprintf(".notte-download-%d", i))
			if err := os.WriteFile(temporaries[i], []byte(fmt.Sprintf("download %d", i)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		start := make(chan struct{})
		errs := make([]error, downloads)
		var wg sync.WaitGroup
		for i := range temporaries {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				errs[i] = placeDownload(temporaries[i], destination, false)
			}(i)
		}
		close(start)
		wg.Wait()
		winner := -1
		for i, err := range errs {
			switch {
			case err == nil && winner >= 0:
				t.Fatalf("round %d: downloads %d and %d both placed the file; one replaced the other", round, winner, i)
			case err == nil:
				winner = i
			case !errors.Is(err, fs.ErrExist):
				t.Fatalf("round %d: download %d: %v", round, i, err)
			}
		}
		if winner < 0 {
			t.Fatalf("round %d: no download was placed", round)
		}
		if got := readFile(t, destination); got != fmt.Sprintf("download %d", winner) {
			t.Fatalf("round %d: destination = %q, want download %d", round, got, winner)
		}
	}
}

func TestPlaceDownloadWithoutHardLinksDoesNotFollowSymlink(t *testing.T) {
	withoutHardLinks(t)
	dir := t.TempDir()
	temporary := filepath.Join(dir, ".notte-download-1")
	if err := os.WriteFile(temporary, []byte("download"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "report.pdf")
	if err := os.Symlink(target, destination); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := placeDownload(temporary, destination, false); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("placeDownload = %v, want fs.ErrExist", err)
	}
	if got := readFile(t, target); got != "keep" {
		t.Fatalf("symlink target was written: %q", got)
	}
}
