package cmd

import (
	"path/filepath"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// A name the server chose decides where a download is written only when
// nothing would act on a file of that name: no shell, build tool, project
// loader or file manager. Such names are refused rather than renamed, so the
// user picks one with --path. The lists below hold the names those tools look
// for in the directory they run in; a name the user typed is never checked.

// projectFileNames are file names a build tool, package manager, language
// runtime or file manager reads from the directory it runs in, folded (see
// foldName). Hidden files (a leading dot) are refused separately.
var projectFileNames = map[string]bool{
	// make, just, rake, task and similar runners
	"makefile": true, "gnumakefile": true, "bsdmakefile": true, "justfile": true,
	"rakefile": true, "taskfile.yml": true, "taskfile.yaml": true, "taskfile.dist.yml": true,
	"taskfile.dist.yaml": true, "magefile.go": true, "earthfile": true, "tiltfile": true,
	"procfile": true, "vagrantfile": true, "dockerfile": true, "containerfile": true,
	"compose.yml": true, "compose.yaml": true, "docker-compose.yml": true, "docker-compose.yaml": true,
	// JavaScript
	"package.json": true, "package-lock.json": true, "npm-shrinkwrap.json": true,
	"yarn.lock": true, "pnpm-lock.yaml": true, "pnpm-workspace.yaml": true,
	"bunfig.toml": true, "deno.json": true, "deno.jsonc": true,
	// Python
	"pyproject.toml": true, "setup.py": true, "setup.cfg": true, "requirements.txt": true,
	"pipfile": true, "tox.ini": true, "pytest.ini": true, "noxfile.py": true,
	// Ruby, PHP
	"gemfile": true, "gemfile.lock": true, "composer.json": true,
	// Go, Rust
	"go.mod": true, "go.sum": true, "go.work": true, "cargo.toml": true, "build.rs": true,
	// JVM
	"build.gradle": true, "build.gradle.kts": true, "settings.gradle": true,
	"settings.gradle.kts": true, "gradlew": true, "gradlew.bat": true,
	"gradle.properties": true, "pom.xml": true, "mvnw": true, "mvnw.cmd": true,
	"build.sbt": true, "build.xml": true,
	// C, C++, Bazel, Nix, Swift
	"cmakelists.txt": true, "meson.build": true, "configure": true,
	"build": true, "build.bazel": true, "workspace": true, "workspace.bazel": true,
	"module.bazel": true, "flake.nix": true, "shell.nix": true, "default.nix": true,
	"devbox.json": true, "package.swift": true,
	// Environment managers
	"mise.toml": true, "rust-toolchain": true, "rust-toolchain.toml": true,
	// Windows Explorer reads these when it opens the folder
	"desktop.ini": true, "autorun.inf": true, "thumbs.db": true,
}

// actedOnExtensions are extensions of files that a program runs or loads from
// the working directory by their name alone, or that a file manager acts on
// when the folder is opened, folded and with their dot.
var actedOnExtensions = map[string]bool{
	// cmd.exe runs a program from the working directory before PATH, for every
	// extension in the default PATHEXT; PowerShell scripts and DLLs next to it.
	".com": true, ".exe": true, ".bat": true, ".cmd": true, ".vbs": true, ".vbe": true,
	".js": true, ".jse": true, ".wsf": true, ".wsh": true, ".msc": true, ".ps1": true,
	".psm1": true, ".psd1": true, ".dll": true, ".scr": true, ".pif": true, ".cpl": true,
	".hta": true, ".msi": true, ".jar": true,
	// Explorer, Finder and Linux desktops act on these when the folder is shown
	// or the file is opened.
	".lnk": true, ".url": true, ".scf": true, ".library-ms": true,
	".searchconnector-ms": true, ".desktop": true, ".command": true, ".terminal": true,
	// Python imports source from the working directory under python -m and
	// -c, shadowing the module of the same name (json.py, conftest.py,
	// sitecustomize.py).
	".py": true, ".pyc": true, ".pth": true,
}

// windowsDeviceNames are the names Windows maps to a device whatever their
// extension, folded.
var windowsDeviceNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true, "conin$": true, "conout$": true,
	"clock$": true,
}

// foldName returns the form a lookup that ignores case and Unicode width
// would compare: macOS and Windows file systems ignore case with Unicode
// folding, so a Kelvin sign K matches k and "MAKEFILE" opens "Makefile".
func foldName(name string) string {
	return cases.Fold().String(norm.NFKC.String(name))
}

// refusedDownloadReason reports why a name the server chose must not be used,
// or "" when it may be. name is a single path element.
func refusedDownloadReason(name string) string {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." {
		return "nothing usable is left"
	}
	for _, r := range name {
		switch {
		case r == unicode.ReplacementChar:
			return "it is not valid text"
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return "it holds a control or invisible character"
		case strings.ContainsRune(`<>:"|?*\/`, r):
			return "it holds a character Windows gives a meaning"
		}
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "it ends with a dot or a space, which Windows removes"
	}
	folded := foldName(name)
	if strings.HasPrefix(name, ".") || strings.HasPrefix(folded, ".") {
		return "it is a hidden file, which shells and tools read as configuration"
	}
	if projectFileNames[folded] {
		return "build tools and project loaders read a file of that name"
	}
	if actedOnExtensions[filepath.Ext(folded)] {
		return "programs run or load a file with that extension from the folder"
	}
	stem, _, _ := strings.Cut(folded, ".")
	stem = strings.TrimRight(stem, " ")
	if windowsDeviceNames[stem] || isWindowsPortName(stem) {
		return "Windows reserves it for a device"
	}
	return ""
}

// isWindowsPortName reports COM0-9 and LPT0-9, with the superscript digits
// Windows also accepts.
func isWindowsPortName(stem string) bool {
	if !strings.HasPrefix(stem, "com") && !strings.HasPrefix(stem, "lpt") {
		return false
	}
	digit := []rune(stem[3:])
	return len(digit) == 1 && (unicode.IsDigit(digit[0]) || strings.ContainsRune("\u00b9\u00b2\u00b3", digit[0]))
}
