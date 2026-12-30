package cmd

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/bundle"
	"github.com/nottelabs/notte-cli/internal/project"
)

var stackStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show what has changed since the last deploy",
	Long: `Compare each function and connector against what the lockfile says was
last deployed, and report which of them a shared module edit would affect.

Offline: it bundles locally and compares hashes, and does not call the API.`,
	Args: cobra.NoArgs,
	RunE: runStackStatus,
}

func init() { stackCmd.AddCommand(stackStatusCmd) }

type statusRow struct {
	// Kind is "connector" for a connector, empty for a function.
	Kind string `json:"kind,omitempty"`
	// Slug is a connector's catalog slug.
	Slug string `json:"slug,omitempty"`
	// Revision is the connector revision the lock says env holds.
	Revision int `json:"revision,omitempty"`
	// Name is the function's ID: its name, prefixed with its project's folder
	// when it is in one.
	Name string `json:"name"`
	// Project is the name in the function's project.toml, empty outside one.
	Project string `json:"project,omitempty"`
	// Move is the project change the next deploy makes, from the project the
	// lock says deploy last set: into project "B", or out of project "A".
	Move    string   `json:"move,omitempty"`
	State   string   `json:"state"`
	Sources []string `json:"sources"`
	Version string   `json:"version,omitempty"`
	Problem string   `json:"problem,omitempty"`
}

func runStackStatus(cmd *cobra.Command, args []string) error {
	cfg, err := loadStack()
	if err != nil {
		return err
	}
	// status is offline, so it resolves the label without building a client:
	// naming an endpoint it never contacts would still have to be right.
	dest, err := resolveStackTarget(cfg)
	if err != nil {
		return err
	}
	env := dest.Env
	lock, err := project.LoadLock(cfg.Root)
	if err != nil {
		return err
	}
	functions, connectors, err := project.DiscoverAll(cfg)
	if err != nil {
		return err
	}

	fsys := os.DirFS(cfg.FunctionsPath())
	rows := make([]statusRow, 0, len(functions))
	// usedBy is the inverse of the import graph, which is what makes a shared
	// edit legible: a change to _shared/http.py is invisible in a per-function
	// diff, but it changes the artifact of everything that imports it.
	usedBy := map[string][]string{}

	for _, fn := range functions {
		row := statusRow{Name: fn.ID()}
		if fn.Project != nil {
			row.Project = fn.Project.Name
		}
		res, err := bundle.Bundle(fsys, fn.Entrypoint, bundle.Options{Header: bundleHeader(fn.ID())})
		if err != nil {
			row.State, row.Problem = "broken", err.Error()
			rows = append(rows, row)
			continue
		}
		row.Sources = res.Sources
		for _, src := range res.Sources {
			usedBy[src] = append(usedBy[src], fn.ID())
		}

		state, known := lock.State(fn.Entrypoint, env)
		if known {
			if move := projectToSend(fn, state.Project, false); move != nil {
				row.Move = plannedWrite{project: move, recorded: state.Project}.projectNote()
			}
		}
		switch {
		case !known:
			row.State = "not deployed"
		case state.SourceSHA256 != res.SourceSHA256:
			row.State, row.Version = "drifted", state.Version
		case row.Move != "":
			row.State, row.Version = "project changed", state.Version
		default:
			row.State, row.Version = "up to date", state.Version
		}
		rows = append(rows, row)
	}

	// A connector is compared on its bundle without the revision, which is
	// what deploy records: the revision is only chosen at deploy time.
	checks, err := bundleConnectors(cfg, connectors)
	if err != nil {
		return err
	}
	connRows := make([]statusRow, 0, len(checks))
	slugs := map[string]bool{}
	for _, k := range checks {
		row := statusRow{Kind: "connector", Name: k.conn.Name, Slug: k.result.Slug, Sources: k.result.Sources}
		slugs[k.result.Slug] = true
		for _, src := range k.result.Sources {
			usedBy[src] = append(usedBy[src], k.conn.Name+" (connector)")
		}
		state, known := lock.ConnectorState(k.result.Slug, env)
		if known {
			row.Revision = state.Revision
		}
		switch {
		case k.result.ContentSHA256 == "":
			row.State, row.Problem = "broken", strings.Join(k.result.Problems, "; ")
		case !known:
			row.State = "not deployed"
		case state.ContentSHA256 != k.result.ContentSHA256:
			row.State = "drifted"
		default:
			row.State = "up to date"
		}
		connRows = append(connRows, row)
	}

	// Anything in the lock with no file is a rename or a deletion. Reported,
	// never acted on: absence is not an instruction.
	var orphaned []string
	present := map[string]bool{}
	for _, fn := range functions {
		present[fn.Entrypoint] = true
	}
	for _, entry := range lock.Functions {
		if _, deployed := entry.Envs[env]; deployed && !present[entry.Path] {
			orphaned = append(orphaned, entry.Path)
		}
	}
	for _, entry := range lock.Connectors {
		if _, deployed := entry.Envs[env]; deployed && !slugs[entry.Slug] {
			orphaned = append(orphaned, entry.Slug+" (connector)")
		}
	}
	sort.Strings(orphaned)

	shared := sharedSources(usedBy)

	if IsJSONOutput() {
		return GetFormatter().Print(map[string]any{
			"env": env, "functions": rows, "connectors": connRows, "orphaned": orphaned, "shared": shared,
		})
	}

	PrintInfo(fmt.Sprintf("environment: %s\n", env))
	for _, r := range rows {
		var line string
		switch r.State {
		case "up to date":
			line = fmt.Sprintf("  ✓ %-24s %s", r.Name, r.Version)
		case "drifted":
			line = fmt.Sprintf("  ✗ %-24s drifted from %s", r.Name, r.Version)
		case "not deployed":
			line = fmt.Sprintf("  + %-24s not deployed to %s", r.Name, env)
		case "project changed":
			line = fmt.Sprintf("  → %-24s %s, moves %s on the next deploy", r.Name, r.Version, r.Move)
		default:
			line = fmt.Sprintf("  ! %-24s %s", r.Name, r.Problem)
		}
		if r.Project != "" && r.Move == "" {
			line += fmt.Sprintf(" (project %q)", r.Project)
		}
		if r.State == "drifted" && r.Move != "" {
			line += ", and moves " + r.Move
		}
		PrintInfo(line)
	}
	for _, r := range connRows {
		label := r.Name + " (connector)"
		if r.Slug != r.Name {
			label = fmt.Sprintf("%s (connector %s)", r.Name, r.Slug)
		}
		switch r.State {
		case "up to date":
			PrintInfo(fmt.Sprintf("  ✓ %-24s revision %d", label, r.Revision))
		case "drifted":
			PrintInfo(fmt.Sprintf("  ✗ %-24s drifted from revision %d", label, r.Revision))
		case "not deployed":
			PrintInfo(fmt.Sprintf("  + %-24s not deployed to %s", label, env))
		default:
			PrintInfo(fmt.Sprintf("  ! %-24s %s", label, r.Problem))
		}
	}
	for _, path := range orphaned {
		PrintInfo(fmt.Sprintf("  ? %-24s in the lockfile but not on disk (renamed or removed)", path))
	}
	if len(shared) > 0 {
		PrintInfo("\nshared modules:")
		for _, s := range shared {
			noun := "function(s)"
			if len(connectors) > 0 {
				noun = "unit(s)"
			}
			PrintInfo(fmt.Sprintf("  %-30s → %d %s: %s", s.Path, len(s.Functions), noun, strings.Join(s.Functions, ", ")))
		}
	}
	return nil
}

type sharedSource struct {
	Path      string   `json:"path"`
	Functions []string `json:"functions"`
}

// sharedSources are the files more than one function bundles in.
func sharedSources(usedBy map[string][]string) []sharedSource {
	var out []sharedSource
	for path, users := range usedBy {
		if len(users) < 2 {
			continue
		}
		sort.Strings(users)
		out = append(out, sharedSource{Path: path, Functions: users})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
