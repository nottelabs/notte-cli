package cmd

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// Names a server may send that a shell, a build tool, a project loader or the
// file manager would act on once they sit in the working directory. Without
// --path none of them is saved.
var refusedDownloadNames = []string{
	// Hidden files: shell startup files, direnv, dotenv, package managers, git.
	".zshrc", ".bashrc", ".bash_profile", ".profile", ".envrc", ".env", ".npmrc",
	".gitconfig", ".gitattributes", ".tool-versions", ".git", ".ZshRc",
	// Build and project files, in any case (macOS and Windows file systems
	// ignore case).
	"Makefile", "makefile", "GNUmakefile", "MAKEFILE", "justfile", "Rakefile",
	"Gemfile", "package.json", "pyproject.toml", "setup.py", "conftest.py",
	"sitecustomize.py", "go.mod", "Cargo.toml", "build.rs", "build.gradle",
	"gradlew", "pom.xml", "CMakeLists.txt", "flake.nix", "mise.toml",
	"Taskfile.yml", "desktop.ini", "autorun.inf", "binding.gyp",
	// Python source and native modules shadow a module of the same name under
	// python -m/-c.
	"json.py", "requests.py", "json.so", "json.pyd", "index.node",
	// Files Windows runs from the working directory or acts on when the folder
	// is opened.
	"git.exe", "git.bat", "python.cmd", "npm.com", "notte.ps1", "run.vbs",
	"tool.js", "Report.LNK", "page.url", "@x.scf", "dll.dll", "x.command",
	"x.desktop", "x.library-ms",
	// Windows device names, with or without an extension.
	"CON", "nul", "nul.txt", "COM1", "lpt9.log", "AUX.json", "CONIN$", "com\u00b9",
	// Trailing dots and spaces, which Windows strips: "Makefile." is Makefile.
	"Makefile.", "Makefile ", "report.txt.", "report.txt ",
	// Lookalikes that a case-insensitive file system or a lookup that folds
	// Unicode treats as a refused name: Kelvin sign K, long s, fullwidth
	// letters and a one-dot leader.
	"Ma\u212aefile", "\u017fetup.py", "\uff2dakefile", "\u2024zshrc",
	// Fullwidth forms of a trailing dot, an asterisk and a slash before an
	// extension.
	"Makefile\uff0e", "a\uff0ab.txt", "report\uff0f.exe",
	// Control and invisible characters, and characters Windows gives a meaning.
	"report\x00.txt", "report\n.txt", "report\x1b[31m.txt", "report\u0085.txt",
	"report\u202egnp.exe", "report\u200b.txt", "report:stream.txt",
	"a<b.txt", "a|b.txt", "a?b.txt", "a*b.txt", `a"b.txt`,
	// A leading dash: `tar cf out.tar *` reads it as an option (fullwidth too).
	"--checkpoint=1", "--checkpoint-action=exec=sh x.sh", "-rf", "\uff0d-help.txt",
	// Nothing usable left.
	"", " ", ".", "..", "/", "../",
	// Code and configuration that tools load from the folder by its name:
	// config files (eslint, vite, next, tailwind, playwright, jest), Go and
	// shell sources, Terraform, Compose overrides, Ansible, Homebrew and
	// CocoaPods.
	"eslint.config.mjs", "next.config.mjs", "vite.config.ts", "tailwind.config.cjs",
	"playwright.config.js", "jest.config.json", "babel.config.json", "x_test.go", "main.go",
	"run.sh", "setup.bash", "install.zsh", "prod.tfvars", "main_override.tf",
	"x.auto.tfvars.json", "main.tf.json", "compose.override.yml",
	"docker-compose.override.yaml", "ansible.cfg", "Brewfile", "Podfile", "Fastfile",
	"Dangerfile", "Guardfile", "Snakefile", "Jenkinsfile", "configure", "BUILD", "WORKSPACE",
	"index.ts", "x.mts", "x.rb", "x.pl", "x.php", "x.lua", "x.toml", "x.ini", "x.cfg",
	"x.yaml", "x.xsh", "x.fish", "x.nu",
	// Names with a document or data extension that tools still read on their own.
	"PACKAGE.JSON", "composer.json", "deno.json", "nodemon.json", "vercel.json",
	"requirements.txt", "pom.xml", "AGENTS.md", "CLAUDE.md", "GEMINI.md", "opencode.json",
	"mcp.json", "dprint.json",
	// An extension written with a fullwidth dot is no extension, and a name
	// with no extension (such as a bare file ID) is not saved without --path.
	"report\uff0epdf", "file-id",
}

var acceptedDownloadNames = []string{
	"report.csv", "export_2026-12-24.json", "batch_0.json", "REPORT.PDF", "photo.JPEG",
	"vite.config.ts.download", "export.jsonl", "trace.har", "file.bin", "dump.dat",
	"nuget.config.download",
	"rapport-\u00e9t\u00e9.pdf", "\u5831\u544a.xlsx", "page.html", "screenshot.png",
	"Makefile.txt", "notes.md", "makefile-notes.pdf", "data.tar.gz",
	"console.log", "nullable.txt", "con-fig.txt", "COM10.txt", "make file.txt",
	// Not device names: a non-ASCII digit, and a space Windows keeps.
	"com\u0663.txt", "nul\u1680.log",
}

func TestSafeDownloadNameRefusesNamesToolsActOn(t *testing.T) {
	for _, name := range refusedDownloadNames {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			if got, ok := safeDownloadName(name); ok {
				t.Fatalf("safeDownloadName(%q) = %q, want refused", name, got)
			}
			if _, err := downloadFileName(name); err == nil || !strings.Contains(err.Error(), "--path") {
				t.Fatalf("downloadFileName(%q) error = %v, want a refusal naming --path", name, err)
			}
		})
	}
}

func TestSafeDownloadNameKeepsOrdinaryNames(t *testing.T) {
	for _, name := range acceptedDownloadNames {
		if got, ok := safeDownloadName(name); !ok || got != name {
			t.Errorf("safeDownloadName(%q) = %q, %v; want it kept", name, got, ok)
		}
	}
	// A path keeps only its last element, which is then checked.
	if got, ok := safeDownloadName("../../dir/report.csv"); !ok || got != "report.csv" {
		t.Errorf("safeDownloadName(path) = %q, %v", got, ok)
	}
	if _, ok := safeDownloadName("dir/sub/.zshrc"); ok {
		t.Error("a refused last element was kept")
	}
}

// files download without --path: a server name such as .zshrc or Makefile is
// refused and nothing is created, even when the name is still free and even
// with --force (which only allows replacing an existing file).
func TestRunFilesDownloadRefusesNamesToolsActOn(t *testing.T) {
	for _, name := range []string{
		".zshrc", ".envrc", "Makefile", "MAKEFILE", "package.json", "git.exe", "Makefile.",
		"eslint.config.mjs", "vite.config.ts", "x_test.go", "Brewfile", "Podfile", "run.sh", "prod.tfvars",
		"compose.override.yml", "ansible.cfg",
	} {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/force=%v", name, force), func(t *testing.T) {
				dir, err := runServerNamedDownload(t, fmt.Sprintf(`attachment; filename=%q`, name), force, nil)
				if err == nil || !strings.Contains(err.Error(), "refusing to save") || !strings.Contains(err.Error(), "--path") {
					t.Fatalf("name %q was not refused: %v", name, err)
				}
				entries, readErr := os.ReadDir(dir)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if len(entries) != 0 {
					t.Fatalf("download left %v in the working directory", entries)
				}
			})
		}
	}
}

// The same name the user chooses with --path is saved: the check applies only
// to names the server chose.
func TestRunFilesDownloadExplicitPathMayUseAnyName(t *testing.T) {
	dir, err := runServerNamedDownload(t, `attachment; filename=".zshrc"`, false, nil)
	if err == nil {
		t.Fatal("server name was not refused")
	}
	origOutput := filesDownloadOutput
	t.Cleanup(func() { filesDownloadOutput = origOutput })
	filesDownloadOutput = filepath.Join(dir, "Makefile")
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	if err := runFilesDownload(cmd, []string{"file-id"}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "Makefile")); got != "from-server" {
		t.Fatalf("content = %q", got)
	}
}

// sessions network --path <folder>: a batch key whose last element is refused
// is not saved in the folder.
func TestDownloadNetworkBatchRefusesNamesToolsActOn(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{
		"logs/sess/.envrc", "logs/sess/Makefile", "logs/sess/conftest.py",
		"logs/sess/vite.config.ts", "logs/sess/x_test.go",
	} {
		err := downloadNetworkBatch("https://files.test/never-fetched", dir, key, false)
		if err == nil || !strings.Contains(err.Error(), "refusing to save") {
			t.Fatalf("key %q was not refused: %v", key, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("batches left %v in the folder", entries)
	}
}

// Every function that saves a download through saveDownload takes its name
// from checkDownloadName (directly, or through safeDownloadName or
// downloadFileName), or from a path the user typed. A new command that saves under a server name without it
// fails here; add it to userChosenPath only when the name is the user's.
func TestDownloadsUseSafeDownloadName(t *testing.T) {
	userChosenPath := map[string]bool{}
	fset := token.NewFileSet()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Name.Name == "saveDownload" {
				continue
			}
			calls := map[string]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if ident, ok := call.Fun.(*ast.Ident); ok {
						calls[ident.Name] = true
					}
				}
				return true
			})
			if !calls["saveDownload"] {
				continue
			}
			found++
			if !calls["safeDownloadName"] && !calls["downloadFileName"] && !calls["checkDownloadName"] && !userChosenPath[fn.Name.Name] {
				t.Errorf("%s saves a download without checking its name with checkDownloadName", fn.Name.Name)
			}
		}
	}
	if found == 0 {
		t.Fatal("found no caller of saveDownload: the check above no longer runs")
	}
}

// Without a Content-Disposition name the file ID would be the name. It has no
// extension, so the user is asked to choose one with --path.
func TestRunFilesDownloadWithoutServerNameAsksForPath(t *testing.T) {
	dir, err := runServerNamedDownload(t, "", false, nil)
	if err == nil || !strings.Contains(err.Error(), "--path") {
		t.Fatalf("download without a name = %v, want a refusal naming --path", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("download left %v in the working directory", entries)
	}
}
