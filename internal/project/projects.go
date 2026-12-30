package project

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// ProjectMarker makes a folder under functions/ a Notte function project: the
// console's grouping of functions, which is also what a GitHub link attaches
// to. A folder without one is only a grouping folder, as before.
//
// An explicit file rather than "every first-level folder" keeps plain grouping
// folders possible, and gives the project's name and description a home.
const ProjectMarker = "project.toml"

// ProjectConfig is project.toml.
type ProjectConfig struct {
	// Name is the project's name in the workspace. The API normalizes it as
	// NormalizeProjectName does, matches it ignoring case, and creates the
	// project when the workspace has none of that name.
	Name        string `toml:"name"`
	Description string `toml:"description"`
}

// Project is a folder holding a project.toml.
type Project struct {
	// Dir is slash-separated and relative to the functions directory.
	Dir string
	ProjectConfig
}

// loadProject reads rel/project.toml, or returns nil when the folder has none.
func loadProject(root, rel string) (*Project, error) {
	file := path.Join(root, rel, ProjectMarker)
	if _, err := os.Stat(file); os.IsNotExist(err) {
		return nil, nil
	}
	shown := path.Join(rel, ProjectMarker)
	cfg, has, err := loadSidecar[ProjectConfig](filepath.FromSlash(file))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	name := NormalizeProjectName(cfg.Name)
	if !has || name == "" {
		return nil, fmt.Errorf("%s needs a name: name = %q", shown, path.Base(rel))
	}
	if n := projectNameLength(name); n > MaxProjectNameLength {
		return nil, fmt.Errorf("%s: name is %d characters as the API counts them (UTF-16 code units); a project name has at most %d",
			shown, n, MaxProjectNameLength)
	}
	cfg.Name = name
	return &Project{Dir: rel, ProjectConfig: cfg}, nil
}

// MaxProjectNameLength is the API's limit on a project name, in UTF-16 code
// units as JavaScript counts a string's length.
const MaxProjectNameLength = 80

// NormalizeProjectName is the console's normalizeProjectName, which the API
// applies to the project field too: trimmed, and every run of whitespace one
// space, with JavaScript's whitespace (U+FEFF counts, U+0085 does not). The
// same rule here means a name check accepts is one the API accepts, and two
// folders the API would read as one project are caught before an upload.
func NormalizeProjectName(raw string) string {
	return strings.Join(strings.FieldsFunc(raw, isJSSpace), " ")
}

// SameProject reports whether two project names name one project: the API
// matches normalized names ignoring case.
func SameProject(a, b string) bool {
	return strings.EqualFold(NormalizeProjectName(a), NormalizeProjectName(b))
}

// projectNameLength is the name's length as JavaScript counts it.
func projectNameLength(name string) int {
	return len(utf16.Encode([]rune(name)))
}

// isJSSpace is what JavaScript's trim() removes and \s matches: ECMAScript's
// WhiteSpace and LineTerminator. Unlike unicode.IsSpace it holds U+FEFF and
// not U+0085.
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\u1680', '\u2028', '\u2029', '\u202f', '\u205f', '\u3000', '\ufeff':
		return true
	}
	return r >= '\u2000' && r <= '\u200a'
}
