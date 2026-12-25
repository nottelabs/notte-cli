package cmd

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

// networkLogsServer returns a response listing batches under the given keys.
// Batch i is served at /<i> with the body batchBody(i), so two batches with
// the same name can be told apart on disk.
func networkLogsServer(t *testing.T, keys ...string) *api.NetworkLogsResponse {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("log from server " + strings.TrimPrefix(r.URL.Path, "/")))
	}))
	t.Cleanup(server.Close)
	logs := &api.NetworkLogsResponse{SessionId: sessionIDTest}
	for i, key := range keys {
		url := fmt.Sprintf("%s/%d", server.URL, i)
		logs.Batches = append(logs.Batches, api.NetworkBatchFile{Key: key, DownloadUrl: &url})
	}
	return logs
}

func batchBody(i int) string {
	return fmt.Sprintf("log from server %d", i)
}

func runNetworkDownload(t *testing.T, logs *api.NetworkLogsResponse, dir string, force bool) error {
	t.Helper()
	_, err := runNetworkDownloadOutput(t, logs, dir, force)
	return err
}

func runNetworkDownloadOutput(t *testing.T, logs *api.NetworkLogsResponse, dir string, force bool) (string, error) {
	t.Helper()
	orig := sessionNetworkForce
	sessionNetworkForce = force
	t.Cleanup(func() { sessionNetworkForce = orig })
	var err error
	stdout, stderr := testutil.CaptureOutput(func() {
		err = downloadNetworkLogs(logs, dir)
	})
	return stdout + stderr, err
}

// A batch key is chosen by the server: the file it names must not replace a
// file already in the folder.
func TestNetworkDownloadNeverReplacesExistingFile(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "batch-0.har")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runNetworkDownload(t, networkLogsServer(t, "sessions/abc/batch-0.har"), dir, false)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("downloadNetworkLogs error = %v, want an already exists error", err)
	}
	if got := readFile(t, existing); got != "keep" {
		t.Fatalf("batch-0.har = %q, want it unchanged", got)
	}
}

// Nor may it write through a symlink planted under that name.
func TestNetworkDownloadNeverFollowsSymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "batch-1.har")); err != nil {
		t.Fatal(err)
	}
	err := runNetworkDownload(t, networkLogsServer(t, "sessions/abc/batch-1.har"), dir, false)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("downloadNetworkLogs error = %v, want an already exists error", err)
	}
	if got := readFile(t, outside); got != "keep" {
		t.Fatalf("symlink target = %q, want it unchanged", got)
	}
	// --force replaces the link itself, never the file it points to.
	if err := runNetworkDownload(t, networkLogsServer(t, "sessions/abc/batch-1.har"), dir, true); err != nil {
		t.Fatalf("downloadNetworkLogs with force: %v", err)
	}
	if got := readFile(t, outside); got != "keep" {
		t.Fatalf("symlink target after --force = %q, want it unchanged", got)
	}
	info, err := os.Lstat(filepath.Join(dir, "batch-1.har"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("batch-1.har is still a symlink after --force")
	}
	if got := readFile(t, filepath.Join(dir, "batch-1.har")); got != batchBody(0) {
		t.Fatalf("batch-1.har = %q", got)
	}
}

// A key whose last element is the folder itself or its parent is refused
// instead of being written as "." or "..".
func TestNetworkDownloadRefusesDirectoryNames(t *testing.T) {
	for _, key := range []string{"sessions/abc/..", "sessions/abc/.", "/", ""} {
		t.Run(key, func(t *testing.T) {
			dir := t.TempDir()
			err := runNetworkDownload(t, networkLogsServer(t, key), dir, false)
			if err == nil || !strings.Contains(err.Error(), "refusing to save") {
				t.Fatalf("downloadNetworkLogs(%q) error = %v, want a refusal", key, err)
			}
			entries, readErr := os.ReadDir(dir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if len(entries) != 0 {
				t.Fatalf("folder holds %d entries after a refused key", len(entries))
			}
		})
	}
}

// Two batches with the same last element do not overwrite each other: the
// first one saved is kept whole and the second is reported as a collision.
func TestNetworkDownloadSameNameTwice(t *testing.T) {
	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })
	dir := t.TempDir()
	output, err := runNetworkDownloadOutput(t, networkLogsServer(t, "a/batch.har", "b/batch.har"), dir, false)
	if err != nil {
		t.Fatalf("downloadNetworkLogs: %v (one of the two should succeed)", err)
	}
	if !strings.Contains(output, "Warning: 1 download(s) failed") {
		t.Fatalf("output does not report the collision: %q", output)
	}
	if !strings.Contains(output, "Downloaded 1 network logs") {
		t.Fatalf("output does not report exactly one download: %q", output)
	}
	if got := readFile(t, filepath.Join(dir, "batch.har")); got != batchBody(0) && got != batchBody(1) {
		t.Fatalf("batch.har = %q, want one batch's body whole", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("folder holds %d entries, want only batch.har (no leftover temporary files)", len(entries))
	}
}

func TestNetworkDownloadWritesNewFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	if err := runNetworkDownload(t, networkLogsServer(t, "sessions/abc/batch-1.har", "sessions/abc/batch-2.har"), dir, false); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"batch-1.har", "batch-2.har"} {
		if got := readFile(t, filepath.Join(dir, name)); got != batchBody(i) {
			t.Fatalf("%s = %q", name, got)
		}
	}
}

// directFileWriters lists the functions in this package that create or
// truncate a file themselves rather than through saveDownload (a name the
// server chose) or writePrivateTempFile (a new private temp file), with why
// that is safe. Each writes a path the user typed or one the CLI fixes.
var directFileWriters = map[string]string{
	"setCurrentFunction": "fixed state file in the CLI's own config directory",
	"runSessionReplay":   "path the user typed with --path",
	"runPageScreenshot":  "path the user typed",
	"installSkillsTool":  "fixed files embedded in the CLI, in the CLI's own cache directory",
}

// A download saved under a name the server chose must go through
// saveDownload, which never replaces an existing file or follows a symlink.
// A new function that writes a file with os.Create, os.WriteFile or
// os.OpenFile without O_EXCL fails here until it uses saveDownload or is
// added to directFileWriters with its reason.
func TestFileWritersUseSaveDownload(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok || pkg.Name != "os" {
					return true
				}
				switch sel.Sel.Name {
				case "Create", "WriteFile":
				case "OpenFile":
					if len(call.Args) > 1 && mentionsIdent(call.Args[1], "O_EXCL") {
						return true
					}
					if len(call.Args) > 1 && !mentionsIdent(call.Args[1], "O_CREATE") {
						return true
					}
				default:
					return true
				}
				name := fn.Name.Name
				seen[name] = true
				if _, allowed := directFileWriters[name]; !allowed {
					t.Errorf("%s: %s calls os.%s: save downloads through saveDownload, or list it in directFileWriters with why it is safe",
						fset.Position(call.Pos()), name, sel.Sel.Name)
				}
				return true
			})
		}
	}
	for name := range directFileWriters {
		if !seen[name] {
			t.Errorf("directFileWriters lists %s, which no longer writes a file directly: remove it", name)
		}
	}
}

func mentionsIdent(expr ast.Expr, name string) bool {
	found := false
	ast.Inspect(expr, func(node ast.Node) bool {
		if ident, ok := node.(*ast.Ident); ok && ident.Name == name {
			found = true
		}
		return !found
	})
	return found
}
