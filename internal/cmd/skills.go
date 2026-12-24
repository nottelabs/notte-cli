package cmd

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/childproc"
	"github.com/nottelabs/notte-cli/internal/update"
)

// Skill source / skill name. The skill files live in the nottelabs/notte-skills
// repository (vendored here as the notte-skills submodule). Pointing the
// skills tool at nottelabs/notte-cli would clone this repo, where the skills
// are an empty submodule and no SKILL.md is found.
const (
	skillSource = "nottelabs/notte-skills"
	skillName   = "notte-browser"
)

// The skills tool (the `skills` npm package) is pinned: skills_tool holds a
// package.json and a package-lock.json with the integrity of every package, so
// `npm ci` installs exactly that tree or fails. It is installed into the CLI's
// own cache directory and run with node from there.
//
// It is never run through npx: npx runs a `skills` bin of the project in the
// current directory (its package.json bin, or node_modules/.bin up the tree)
// before the registry's, even for a pinned version, and puts the project's
// node_modules/.bin directories first on the tool's PATH, so a cloned
// repository's `skills`, `sh` or `git` would run instead, with the user's
// environment.
const skillsToolVersion = "1.12.2"

// skillsToolNode is the oldest Node.js the pinned skills tool runs on (its
// engines field). npx on an older Node quietly picked an old release instead.
const skillsToolNode = "22.20.0"

//go:embed skills_tool/package.json skills_tool/package-lock.json
var skillsToolFiles embed.FS

var skillAddUpgrade bool

var skillCmd = &cobra.Command{
	Use:   "skill",
	Short: "Manage Notte skills for AI coding assistants",
	Long: `Install and manage Notte skills for AI coding assistants.

Skills provide AI assistants with browser automation capabilities
through natural language commands.`,
}

var skillAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Install the Notte skill for your AI coding assistant",
	Long: `Install the Notte browser automation skill with the skills tool.

This command runs: skills add nottelabs/notte-skills

With --upgrade (or -f), it runs: skills update notte-browser
to refresh an already-installed skill to the latest version.

The skills tool is the skills npm package at a version pinned by this CLI
(` + skillsToolVersion + `), installed with npm into the CLI's cache directory
and run with node (Node.js ` + skillsToolNode + ` or later), never a skills program of the
current project.

The skills tool prompts interactively to pick which AI assistants to install
to. Pass --yes (-y) to skip that prompt and install to all detected
assistants — required when running non-interactively (CI, scripts).

The skill enables AI coding assistants (like Cursor, Claude Code, etc.)
to control browser sessions through natural language commands.`,
	RunE: runSkillAdd,
}

var skillRemoveCmd = &cobra.Command{
	Use:     "remove",
	Aliases: []string{"rm"},
	Short:   "Remove the Notte skill from your AI coding assistant",
	Long: `Remove the Notte browser automation skill with the skills tool.

This command runs: skills remove --skill notte-browser`,
	RunE: runSkillRemove,
}

func init() {
	rootCmd.AddCommand(skillCmd)
	skillCmd.AddCommand(skillAddCmd)
	skillCmd.AddCommand(skillRemoveCmd)

	skillAddCmd.Flags().BoolVarP(&skillAddUpgrade, "upgrade", "f", false,
		"Force a reinstall by updating an already-installed skill to the latest version")
}

func runSkillAdd(cmd *cobra.Command, args []string) error {
	var toolArgs []string
	if skillAddUpgrade {
		PrintInfo("Upgrading Notte skill...")
		toolArgs = []string{"update", skillName}
	} else {
		PrintInfo("Installing Notte skill...")
		toolArgs = []string{"add", skillSource}
	}

	return runSkillsTool(cmd, "skill installation", toolArgs)
}

func runSkillRemove(cmd *cobra.Command, args []string) error {
	PrintInfo("Removing Notte skill...")
	return runSkillsTool(cmd, "skill removal", []string{"remove", "--skill", skillName})
}

// skillsTool returns the program and leading arguments that run the pinned
// skills tool, and a function that removes the installation once the tool has
// exited. Tests replace it.
var skillsTool = installSkillsTool

// runSkillsTool runs the pinned skills tool wired to the current stdio, in the
// current directory (it installs project skills there), without the CLI's
// credentials in its environment.
//
// The skills tool prompts interactively (an agent picker for `add`, a scope
// prompt for `update`/`remove`). With no terminal to answer them those
// prompts silently abort and nothing is installed — which is how a previous
// CI run "succeeded" while installing nothing. Forward the global --yes flag
// as `-y` so non-interactive callers can opt into skipping the prompts.
func runSkillsTool(cmd *cobra.Command, action string, args []string) error {
	if yesFlag {
		args = append(args, "-y")
	}

	program, lead, cleanup, err := skillsTool(cmd.Context())
	if err != nil {
		return fmt.Errorf("%s failed: %w", action, err)
	}
	defer cleanup()

	toolCmd := childproc.Command(cmd.Context(), program, append(lead, args...)...)
	toolCmd.Stdout = os.Stdout
	toolCmd.Stderr = os.Stderr
	toolCmd.Stdin = os.Stdin

	if err := toolCmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("%s failed with exit code %d", action, exitErr.ExitCode())
		}
		return fmt.Errorf("failed to run the skills tool: %w", err)
	}

	return nil
}

// installSkillsTool installs the pinned skills tool with `npm ci` into a new
// directory under the CLI's cache directory, and returns node, the tool's entry
// point and a function that removes that directory.
//
// npm runs in that directory, so it reads no package.json, lockfile or .npmrc
// of the user's project, and with --ignore-scripts it runs no package scripts.
// `npm ci` checks every package against the integrity in the lockfile. Each run
// installs into its own directory, since `npm ci` first deletes node_modules:
// sharing one would let a concurrent `skill add` delete the tool another one
// is about to run. npm's package cache keeps the repeated install quick.
func installSkillsTool(ctx context.Context) (string, []string, func(), error) {
	node, err := exec.LookPath("node")
	if err != nil {
		return "", nil, nil, fmt.Errorf("node not found on PATH; install Node.js %s or later: %w", skillsToolNode, err)
	}
	if err := checkNodeVersion(ctx, node); err != nil {
		return "", nil, nil, err
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		return "", nil, nil, fmt.Errorf("npm not found on PATH; install Node.js %s or later: %w", skillsToolNode, err)
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		return "", nil, nil, fmt.Errorf("finding the cache directory for the skills tool: %w", err)
	}
	parent := filepath.Join(cache, "notte", "skills-tool", skillsToolVersion)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", nil, nil, fmt.Errorf("creating %s: %w", parent, err)
	}
	dir, err := os.MkdirTemp(parent, "run-")
	if err != nil {
		return "", nil, nil, fmt.Errorf("creating a directory for the skills tool in %s: %w", parent, err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	for _, name := range []string{"package.json", "package-lock.json"} {
		data, err := skillsToolFiles.ReadFile("skills_tool/" + name)
		if err != nil {
			cleanup()
			return "", nil, nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			cleanup()
			return "", nil, nil, fmt.Errorf("writing the skills tool's %s: %w", name, err)
		}
	}

	install := childproc.Command(ctx, npm, "ci", "--ignore-scripts", "--no-audit", "--no-fund",
		"--prefer-offline", "--loglevel=error")
	install.Dir = dir
	// npm's own output goes to stderr, so stdout carries only the tool's.
	install.Stdout = os.Stderr
	install.Stderr = os.Stderr
	if err := install.Run(); err != nil {
		cleanup()
		return "", nil, nil, fmt.Errorf("installing the skills tool %s with npm ci in %s: %w", skillsToolVersion, dir, err)
	}

	return node, []string{filepath.Join(dir, "node_modules", "skills", "bin", "cli.mjs")}, cleanup, nil
}

// checkNodeVersion fails unless node is at least skillsToolNode.
func checkNodeVersion(ctx context.Context, node string) error {
	probe := childproc.Command(ctx, node, "--version")
	probe.Dir = os.TempDir()
	out, err := probe.Output()
	if err != nil {
		return fmt.Errorf("checking the version of %s: %w", node, err)
	}
	version := strings.TrimSpace(string(out))
	cmp, err := update.CompareVersions(version, skillsToolNode)
	if err != nil {
		return fmt.Errorf("checking the version of %s: %w", node, err)
	}
	if cmp < 0 {
		return fmt.Errorf("the skills tool needs Node.js %s or later, and %s is %s", skillsToolNode, node, version)
	}
	return nil
}
