package cmd

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Files the CLI writes from a session (downloads, screenshots, replays,
// network logs) show what the session displayed, so they are created readable
// by the user only (0600). This check fails when a new call sets a file's mode
// another way, so whether it holds session data is decided on purpose.
var setsFileMode = regexp.MustCompile(`os\.(WriteFile|OpenFile|Create|Chmod)\(|\.Chmod\(`)

// Calls that set another mode, with the reason.
var notSessionDataMode = map[string]string{
	"cmd/files.go: out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())": "copies the mode of a temporary file os.CreateTemp made 0600",
	"cmd/files.go: if err := tempFile.Chmod(fileMode); err != nil {":                                    "the function source code download, not session data",
}

func TestFilesAreCreatedPrivate(t *testing.T) {
	root := filepath.Join("..")
	var unexpected []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		for _, line := range strings.Split(string(data), "\n") {
			code := strings.TrimSpace(line)
			if strings.HasPrefix(code, "//") || !setsFileMode.MatchString(code) || strings.Contains(code, "0o600") || strings.Contains(code, "0o700") {
				continue
			}
			key := filepath.ToSlash(relative) + ": " + code
			if _, ok := notSessionDataMode[key]; !ok {
				unexpected = append(unexpected, key)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(unexpected) > 0 {
		t.Fatalf("calls that set a file mode other than 0600, add the mode or a reason above:\n%s", strings.Join(unexpected, "\n"))
	}
}
