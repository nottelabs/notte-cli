package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
)

var (
	filesListUploadsFlag   bool
	filesListDownloadsFlag bool
	filesListFrom          string
	filesDownloadOutput    string
	filesDownloadForce     bool
)

const (
	filesSourceUploads = "uploads"
	filesSourceSession = "session"
)

var filesCmd = &cobra.Command{
	Use:   "files",
	Short: "Manage stored files",
	Long:  "Upload, list, and download files owned by a browser session.",
}

var filesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List stored files",
	Long:  `List all files owned by a browser session. Use --from uploads or --from session to filter the source.`,
	RunE:  runFilesList,
}

var filesUploadCmd = &cobra.Command{
	Use:   "upload <file-path>",
	Short: "Upload a file",
	Long:  "Upload a file to a browser session.",
	Args:  cobra.ExactArgs(1),
	RunE:  runFilesUpload,
}

var filesDownloadCmd = &cobra.Command{
	Use:   "download <file-id>",
	Short: "Download a session file by ID",
	Long: "Download a user upload or browser download by its immutable file ID.\n\n" +
		"Without --path the file is saved in the current directory under its own name. A name that a shell, " +
		"build tool or project loader would act on (a hidden file such as .zshrc, Makefile, package.json, " +
		"a Windows program or shortcut) is refused: choose one with --path.",
	Args: cobra.ExactArgs(1),
	RunE: runFilesDownload,
}

func init() {
	rootCmd.AddCommand(filesCmd)
	filesCmd.AddCommand(filesListCmd)
	filesCmd.AddCommand(filesUploadCmd)
	filesCmd.AddCommand(filesDownloadCmd)

	// List command flags
	filesListCmd.Flags().BoolVar(&filesListUploadsFlag, "uploads", false, "List uploaded files")
	filesListCmd.Flags().BoolVar(&filesListDownloadsFlag, "downloads", false, "List downloaded files from a session")
	filesListCmd.Flags().StringVar(&filesListFrom, "from", "", "File source: uploads or session (default all)")
	filesListCmd.Flags().StringVar(&sessionID, "session-id", "", "Session ID (uses current session if not specified)")
	_ = filesListCmd.Flags().MarkDeprecated("uploads", "use --from uploads instead")
	_ = filesListCmd.Flags().MarkDeprecated("downloads", "use --from session instead")

	// Download command flags
	filesDownloadCmd.Flags().StringVar(&sessionID, "session-id", "", "Session ID (uses current session if not specified)")
	filesDownloadCmd.Flags().StringVar(&filesDownloadOutput, "path", "", "Output file path (defaults to current directory)")
	filesDownloadCmd.Flags().BoolVar(&filesDownloadForce, "force", false, "Overwrite the destination if it already exists")
	filesUploadCmd.Flags().StringVar(&sessionID, "session-id", "", "Session ID (uses current session if not specified)")
}

type sessionFile struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Filename  string `json:"filename"`
	MimeType  string `json:"mime_type"`
	Size      int64  `json:"size"`
	Checksum  string `json:"checksum"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	Source    string `json:"source"`
}

type sessionFilesPage struct {
	Files  []sessionFile `json:"files"`
	Total  int           `json:"total"`
	Limit  int           `json:"limit"`
	Offset int           `json:"offset"`
}

// sessionFilesURL is the files endpoint of the selected session, or of one of
// its files when fileID is not empty.
func sessionFilesURL(clientBaseURL, fileID string) (string, error) {
	session, err := api.PathSegment(sessionID)
	if err != nil {
		return "", err
	}
	endpoint := strings.TrimRight(clientBaseURL, "/") + "/sessions/" + session + "/files"
	if fileID == "" {
		return endpoint, nil
	}
	file, err := api.PathSegment(fileID)
	if err != nil {
		return "", err
	}
	return endpoint + "/" + file, nil
}

func resolveFilesSource(from string, uploads, downloads bool) (string, error) {
	if uploads && downloads {
		return "", errUsage("--uploads and --downloads cannot be used together")
	}
	if from != "" && (uploads || downloads) {
		return "", errUsage("--from cannot be combined with --uploads or --downloads")
	}

	if uploads {
		return filesSourceUploads, nil
	}
	if downloads {
		return filesSourceSession, nil
	}

	switch from {
	case "":
		return "", nil
	case filesSourceSession:
		return filesSourceSession, nil
	case filesSourceUploads:
		return filesSourceUploads, nil
	default:
		return "", errUsage("invalid --from value %q: must be uploads or session", from)
	}
}

func resolveDownloadOutputPath(outputPath string) (string, error) {
	resolvedPath := outputPath
	for range 255 {
		info, err := os.Lstat(resolvedPath)
		if os.IsNotExist(err) {
			return resolvedPath, nil
		}
		if err != nil {
			return "", fmt.Errorf("failed to inspect destination: %w", err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return resolvedPath, nil
		}

		target, err := os.Readlink(resolvedPath)
		if err != nil {
			return "", fmt.Errorf("failed to read destination symlink: %w", err)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(resolvedPath), target)
		}
		resolvedPath = filepath.Clean(target)
	}

	return "", fmt.Errorf("destination has too many symlink levels")
}

func downloadFileWithContext(ctx context.Context, fileURL, outputPath string) error {
	resp, err := getPresigned(ctx, http.DefaultClient, fileURL)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	destinationPath, err := resolveDownloadOutputPath(outputPath)
	if err != nil {
		return err
	}

	fileMode := os.FileMode(0o644)
	if info, statErr := os.Stat(destinationPath); statErr == nil {
		if info.IsDir() {
			return fmt.Errorf("destination path is a directory")
		}
		fileMode = info.Mode().Perm()
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("failed to inspect destination: %w", statErr)
	}

	tempFile, err := os.CreateTemp(
		filepath.Dir(destinationPath),
		"."+filepath.Base(destinationPath)+".tmp-*",
	)
	if err != nil {
		return fmt.Errorf("failed to create temporary file: %w", err)
	}
	tempPath := tempFile.Name()
	committed := false
	defer func() {
		_ = tempFile.Close()
		if !committed {
			_ = os.Remove(tempPath)
		}
	}()

	if _, err := io.Copy(tempFile, resp.Body); err != nil {
		return fmt.Errorf("failed to write temporary file: %w", err)
	}
	if err := tempFile.Sync(); err != nil {
		return fmt.Errorf("failed to sync temporary file: %w", err)
	}
	if err := tempFile.Chmod(fileMode); err != nil {
		return fmt.Errorf("failed to set file permissions: %w", err)
	}
	if err := tempFile.Close(); err != nil {
		return fmt.Errorf("failed to close temporary file: %w", err)
	}
	if err := os.Rename(tempPath, destinationPath); err != nil {
		return fmt.Errorf("failed to replace destination: %w", err)
	}
	committed = true
	return nil
}

func runFilesList(cmd *cobra.Command, args []string) error {
	source, err := resolveFilesSource(filesListFrom, filesListUploadsFlag, filesListDownloadsFlag)
	if err != nil {
		return err
	}

	if err := RequireSessionID(); err != nil {
		return err
	}
	client, err := GetClient()
	if err != nil {
		return err
	}
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()
	endpoint, err := sessionFilesURL(client.BaseURL(), "")
	if err != nil {
		return err
	}
	endpoint += "?limit=1000"
	if source == filesSourceUploads {
		endpoint += "&source=user_upload"
	} else {
		endpoint += "&source=session_download"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.HTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if err := HandleAPIResponse(resp, body); err != nil {
		return err
	}
	var page sessionFilesPage
	if err := json.Unmarshal(body, &page); err != nil {
		return fmt.Errorf("failed to parse files response: %w", err)
	}
	if printed, err := PrintListOrEmpty(page.Files, "No files in session "+sessionID, "notte files upload <file-path>"); err != nil {
		return err
	} else if printed {
		return nil
	}
	return render(page.Files)
}

func runFilesUpload(cmd *cobra.Command, args []string) error {
	filePath := args[0]

	// Check if file exists
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		return fmt.Errorf("failed to access file: %w", err)
	}

	if fileInfo.IsDir() {
		return fmt.Errorf("path is a directory, not a file: %s", filePath)
	}
	if err := RequireSessionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	// Open the file
	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("failed to open file: %w", err)
	}
	defer func() { _ = file.Close() }()

	// Create multipart form data in memory (simpler, no race condition)
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	part, err := writer.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		return fmt.Errorf("failed to create form file: %w", err)
	}

	if _, err := io.Copy(part, file); err != nil {
		return fmt.Errorf("failed to copy file data: %w", err)
	}

	_ = writer.Close()

	filename := filepath.Base(filePath)
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()
	endpoint, err := sessionFilesURL(client.BaseURL(), "")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := client.HTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if err := HandleAPIResponse(resp, body); err != nil {
		return err
	}
	var uploaded sessionFile
	if err := json.Unmarshal(body, &uploaded); err != nil {
		return fmt.Errorf("failed to parse upload response: %w", err)
	}
	return printDone(fmt.Sprintf("Uploaded %s as file %s", filename, uploaded.ID), map[string]any{
		"file": uploaded,
	}, "notte files list")
}

func runFilesDownload(cmd *cobra.Command, args []string) error {
	fileID := args[0]
	if err := RequireSessionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	endpoint, err := sessionFilesURL(client.BaseURL(), fileID)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.HTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return readErr
		}
		return HandleAPIResponse(resp, body)
	}
	outputPath := filesDownloadOutput
	// A name the user typed may be a symlink they made on purpose: write
	// through it, as before. A name chosen by the server never follows one.
	followSymlink := outputPath != ""
	if outputPath == "" {
		name := fileID
		if _, params, parseErr := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); parseErr == nil && params["filename"] != "" {
			name = params["filename"]
		}
		if outputPath, err = downloadFileName(name); err != nil {
			return err
		}
	}
	destinationPath := outputPath
	if followSymlink {
		if destinationPath, err = resolveDownloadOutputPath(outputPath); err != nil {
			return err
		}
	}
	if err := saveDownload(resp.Body, destinationPath, outputPath, filesDownloadForce); err != nil {
		return err
	}
	return printDone(fmt.Sprintf("Downloaded file %s to %s", fileID, outputPath), map[string]any{
		"id":      fileID,
		"path":    outputPath,
		"success": true,
	}, "notte files list")
}

// downloadFileName turns a name the server sent (or the file ID) into a file
// name in the current directory. Only its last element is kept, and a name
// safeDownloadName refuses is an error that asks for --path.
func downloadFileName(name string) (string, error) {
	base, reason := checkDownloadName(name)
	if reason != "" {
		return "", fmt.Errorf("refusing to save the download under the name %+q: %s; choose one with --path", name, reason)
	}
	return base, nil
}

// safeDownloadName reduces a name the server chose to its last element. It
// reports false when that element must not be used: nothing usable is left,
// or a shell, build tool, project loader or file manager would act on a file
// of that name (refusedDownloadReason). Every save under a server-chosen name
// goes through it.
func safeDownloadName(name string) (string, bool) {
	base, reason := checkDownloadName(name)
	return base, reason == ""
}

// checkDownloadName returns the last element of name and, when it must not be
// used, the reason.
func checkDownloadName(name string) (string, string) {
	base := filepath.Base(filepath.FromSlash(name))
	if base == string(filepath.Separator) {
		return "", "nothing usable is left"
	}
	if reason := refusedDownloadReason(base); reason != "" {
		return "", reason
	}
	return base, ""
}

// refuseExistingDownload fails when anything, a symlink included, already
// has the destination's name. shownPath is the name the error gives.
func refuseExistingDownload(destinationPath, shownPath string) error {
	if _, err := os.Lstat(destinationPath); err == nil {
		return fmt.Errorf("%s already exists; use --force to overwrite it", shownPath)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("failed to inspect destination: %w", err)
	}
	return nil
}

// saveDownload writes a download to destinationPath. Every command that saves
// a download under a name the server chose goes through it, so none can
// replace a file of the user's. Without force it never replaces an existing
// entry and never follows a symlink, even one created while the body is
// read; with force it replaces the entry itself, a symlink included, never
// the file a symlink points to. The body goes to a temporary file next to the
// destination first, so a failed download leaves nothing behind. shownPath is
// the name errors give.
func saveDownload(body io.Reader, destinationPath, shownPath string, force bool) error {
	if !force {
		if err := refuseExistingDownload(destinationPath, shownPath); err != nil {
			return err
		}
	}
	temporary, err := os.CreateTemp(filepath.Dir(destinationPath), ".notte-download-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if _, err := io.Copy(temporary, body); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := placeDownload(temporaryPath, destinationPath, force); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s already exists; use --force to overwrite it", shownPath)
		}
		return err
	}
	return nil
}

// linkFile is replaced in tests to stand in for a file system without hard
// links.
var linkFile = os.Link

// placeDownload moves the finished download into place. Without force it never
// replaces an existing entry, even one created after the check above: a hard
// link fails if the name exists, whatever it is, and does not follow a
// symlink. On a file system without hard links (FAT, exFAT, some network
// shares) the name is created with O_EXCL instead, which is just as atomic
// and also refuses a symlink, and the download is copied into it.
func placeDownload(temporaryPath, destinationPath string, force bool) error {
	if force {
		return os.Rename(temporaryPath, destinationPath)
	}
	err := linkFile(temporaryPath, destinationPath)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	return copyExclusive(temporaryPath, destinationPath)
}

// copyExclusive copies src to a new file at dst, failing with fs.ErrExist if
// anything already has that name. A failed copy removes the file it created.
func copyExclusive(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	_, err = io.Copy(out, in)
	return err
}
