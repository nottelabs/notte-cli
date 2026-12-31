package cmd

import (
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// A name the server chose decides where a download is written only when
// nothing would act on a file of that name: no shell, build tool, project
// loader, coding agent or file manager. Rather than list every name such a
// program reads, which grows with each tool, a name is kept only when its
// extension is one of a short list of document, data, media and archive
// formats that programs open only when a person asks them to. A name without
// an extension (Makefile, Brewfile) is refused, and so is any other extension
// (.ts, .mjs, .go, .sh, .yml, .tf, .cfg). The few names with such an extension
// that a tool still reads on its own (package.json, CLAUDE.md, main.tf.json,
// jest.config.json) are refused by name. Such names are refused rather than
// renamed, so the user picks one with --path; a name the user typed is never
// checked. The Python and Node SDKs hold the same lists
// (notte_core/file_names.py, node-sdk/src/file-names.ts).

// inertExtensions are extensions of files that programs open only when a
// person asks them to, folded and with their dot. Anything else, or no
// extension, is refused.
var inertExtensions = map[string]bool{
	// Documents and text
	".pdf": true, ".txt": true, ".md": true, ".rtf": true, ".csv": true, ".tsv": true,
	".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true,
	".odt": true, ".ods": true, ".odp": true, ".epub": true, ".ics": true, ".vcf": true,
	".eml": true,
	// Data and logs
	".json": true, ".jsonl": true, ".ndjson": true, ".geojson": true, ".xml": true,
	".parquet": true, ".har": true, ".log": true, ".bin": true, ".dat": true,
	// Web pages, opened in a browser
	".html": true, ".htm": true, ".mhtml": true, ".svg": true,
	// Images
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true,
	".ico": true, ".tif": true, ".tiff": true, ".heic": true, ".avif": true,
	// Audio and video
	".mp3": true, ".wav": true, ".ogg": true, ".m4a": true, ".flac": true, ".aac": true,
	".mp4": true, ".mov": true, ".webm": true, ".mkv": true, ".avi": true,
	// Archives, which act on nothing until a person extracts them
	".zip": true, ".tar": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true,
	".7z": true, ".rar": true, ".zst": true,
	// What the SDK's browser appends to a name it refuses
	".download": true,
}

// projectFileNames are names with an inert extension that a tool still reads
// from the directory it runs in, folded: it runs commands or loads code the
// file names, or a coding agent takes the file as its instructions.
var projectFileNames = map[string]bool{
	// Package managers and task runners
	"package.json": true, "package-lock.json": true, "npm-shrinkwrap.json": true,
	"deno.json": true, "composer.json": true, "devbox.json": true, "requirements.txt": true,
	// Configuration that runs commands (build, deploy, watch, git hooks) or loads code
	"nodemon.json": true, "vercel.json": true, "now.json": true, "firebase.json": true,
	"cdk.json": true, "nx.json": true, "project.json": true, "workspace.json": true,
	"angular.json": true, "lerna.json": true, "wrangler.json": true, "lefthook.json": true,
	"lefthook-local.json": true, "tslint.json": true, "tsconfig.json": true,
	"jsconfig.json": true, "app.json": true, "serverless.json": true, "host.json": true,
	"local.settings.json": true, "dprint.json": true, "vcpkg.json": true,
	"vcpkg-configuration.json": true, "conanfile.txt": true,
	// MCP servers are commands a coding agent starts
	"mcp.json": true, "opencode.json": true, "crush.json": true,
	// Build files
	"cmakelists.txt": true, "pom.xml": true, "build.xml": true, "phpunit.xml": true,
	// Coding agents read these as their instructions
	"agents.md": true, "agent.md": true, "claude.md": true, "claude.local.md": true,
	"gemini.md": true, "qwen.md": true, "crush.md": true, "warp.md": true,
}

// projectFileSuffixes are endings of names a tool loads, whatever comes before
// them, folded: Terraform reads every *.tf.json as configuration and
// *.auto.tfvars.json and terraform.tfvars.json as variables.
var projectFileSuffixes = []string{".tf.json", ".tfvars.json"}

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
	// Each check reads the name as sent and as folded, so a fullwidth dot,
	// slash or asterisk counts as the character it folds to.
	folded := foldName(name)
	for _, form := range []string{name, folded} {
		for _, r := range form {
			switch {
			case r == unicode.ReplacementChar:
				return "it is not valid text"
			case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
				return "it holds a control or invisible character"
			case strings.ContainsRune(`<>:"|?*\/`, r):
				return "it holds a character Windows gives a meaning"
			}
		}
		if strings.HasSuffix(form, ".") || strings.HasSuffix(form, " ") {
			return "it ends with a dot or a space, which Windows removes"
		}
	}
	if strings.HasPrefix(name, ".") || strings.HasPrefix(folded, ".") {
		return "it is a hidden file, which shells and tools read as configuration"
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(folded, "-") {
		return "it starts with a dash, which a command given * reads as an option"
	}
	if projectFileNames[folded] || hasAnySuffix(folded, projectFileSuffixes) {
		return "build tools, project loaders or coding agents read a file of that name"
	}
	// The extension as sent must be the one it folds to: "report．pdf" has none.
	sent := nameExtension(name)
	if sent == "" || !inertExtensions[foldName(sent)] || nameExtension(folded) != foldName(sent) {
		return "it has no extension or one that programs may run or load; only document, data, " +
			"media and archive extensions are kept"
	}
	// x.config.json: Jest, Babel, Capacitor and others read <tool>.config.<ext>.
	// A quarantined name such as nuget.config.download is read by none of them.
	if parts := strings.Split(folded, "."); len(parts) >= 3 && parts[len(parts)-2] == "config" &&
		parts[len(parts)-1] != "download" {
		return "build tools and project loaders read a file of that name"
	}
	stem, _, _ := strings.Cut(folded, ".")
	stem = strings.TrimRight(stem, " ")
	if windowsDeviceNames[stem] || isWindowsPortName(stem) {
		return "Windows reserves it for a device"
	}
	return ""
}

// isWindowsPortName reports COM0-9 and LPT0-9. stem is folded, and NFKC has
// already turned the superscript digits Windows also accepts into ASCII.
func isWindowsPortName(stem string) bool {
	return len(stem) == 4 && (strings.HasPrefix(stem, "com") || strings.HasPrefix(stem, "lpt")) &&
		stem[3] >= '0' && stem[3] <= '9'
}

// nameExtension returns the last extension of name with its dot, or "" when
// it has none (a leading dot does not start one).
func nameExtension(name string) string {
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		return name[dot:]
	}
	return ""
}

func hasAnySuffix(name string, suffixes []string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}
