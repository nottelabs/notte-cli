package project

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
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
	// Name is the project's name in the workspace. The API matches it ignoring
	// case, and requires 1 to 80 characters.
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
	name := strings.TrimSpace(cfg.Name)
	if !has || name == "" {
		return nil, fmt.Errorf("%s needs a name: name = %q", shown, path.Base(rel))
	}
	if len([]rune(name)) > 80 {
		return nil, fmt.Errorf("%s: name is %d characters; a project name has at most 80", shown, len([]rune(name)))
	}
	cfg.Name = name
	return &Project{Dir: rel, ProjectConfig: cfg}, nil
}
