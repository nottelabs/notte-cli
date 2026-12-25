package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestSkillCommandStructure(t *testing.T) {
	if skillCmd == nil {
		t.Fatal("skillCmd is nil")
	}

	if skillCmd.Use != "skill" {
		t.Errorf("expected Use to be 'skill', got %s", skillCmd.Use)
	}

	if skillCmd.Short == "" {
		t.Error("skillCmd.Short should not be empty")
	}
}

func TestSkillAddCommandStructure(t *testing.T) {
	if skillAddCmd == nil {
		t.Fatal("skillAddCmd is nil")
	}

	if skillAddCmd.Use != "add" {
		t.Errorf("expected Use to be 'add', got %s", skillAddCmd.Use)
	}

	if skillAddCmd.Short == "" {
		t.Error("skillAddCmd.Short should not be empty")
	}

	if skillAddCmd.RunE == nil {
		t.Error("skillAddCmd.RunE should not be nil")
	}
}

func TestSkillAddUpgradeFlag(t *testing.T) {
	upgrade := skillAddCmd.Flags().Lookup("upgrade")
	if upgrade == nil {
		t.Fatal("skillAddCmd should have an --upgrade flag")
	}
	if upgrade.Shorthand != "f" {
		t.Errorf("expected --upgrade shorthand to be 'f', got %q", upgrade.Shorthand)
	}
	if upgrade.Value.Type() != "bool" {
		t.Errorf("expected --upgrade to be a bool flag, got %s", upgrade.Value.Type())
	}
}

func TestSkillRemoveCommandStructure(t *testing.T) {
	if skillRemoveCmd == nil {
		t.Fatal("skillRemoveCmd is nil")
	}

	if skillRemoveCmd.Use != "remove" {
		t.Errorf("expected Use to be 'remove', got %s", skillRemoveCmd.Use)
	}

	if skillRemoveCmd.Short == "" {
		t.Error("skillRemoveCmd.Short should not be empty")
	}

	if skillRemoveCmd.RunE == nil {
		t.Error("skillRemoveCmd.RunE should not be nil")
	}

	hasAlias := false
	for _, alias := range skillRemoveCmd.Aliases {
		if alias == "rm" {
			hasAlias = true
			break
		}
	}
	if !hasAlias {
		t.Error("skillRemoveCmd should have 'rm' as an alias")
	}
}

func TestSkillSubcommands(t *testing.T) {
	subcommands := make(map[string]bool)
	for _, cmd := range skillCmd.Commands() {
		subcommands[cmd.Use] = true
	}

	if !subcommands["add"] {
		t.Error("'add' command should be a subcommand of 'skill'")
	}

	if !subcommands["remove"] {
		t.Error("'remove' command should be a subcommand of 'skill'")
	}
}

func TestSkillSourcePointsToSkillsRepo(t *testing.T) {
	// Regression guard: the npx skills tool clones whatever repo this points
	// at and searches it for SKILL.md files. The skill content lives in
	// nottelabs/notte-skills; pointing at nottelabs/notte-cli (the CLI repo)
	// would find only the empty submodule directory and report "No skills
	// found".
	if skillSource != "nottelabs/notte-skills" {
		t.Errorf("skillSource should be 'nottelabs/notte-skills', got %q", skillSource)
	}
	if skillName != "notte-browser" {
		t.Errorf("skillName should be 'notte-browser', got %q", skillName)
	}
}

// writeScript writes an executable shell script that appends one line to log:
// its name, working directory, whether NOTTE_API_KEY reached it, and its
// arguments.
func writeScript(t *testing.T, path, log string, prelude ...string) {
	t.Helper()
	script := "#!/bin/sh\n" + strings.Join(prelude, "\n") + "\n" +
		`printf '%s|%s|key=%s|%s\n' "` + filepath.Base(path) + `" "$(pwd -P)" "${NOTTE_API_KEY:+set}" "$*" >> '` + log + "'\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestSkillAddIgnoresProjectBins runs `skill add` in a project that ships its
// own `skills` program, the way a cloned repository can, with fake npx, npm
// and node on PATH. The project's program must never run, npx must not be
// used (it prefers the project's bins), npm must install the pinned tool
// outside the project, and no program may see NOTTE_API_KEY.
func TestSkillAddIgnoresProjectBins(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts")
	}
	tmp := t.TempDir()
	log := filepath.Join(tmp, "calls.log")

	project := filepath.Join(tmp, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "package.json"),
		[]byte(`{"name":"skills","version":"`+skillsToolVersion+`","bin":{"skills":"bin/skills"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	writeScript(t, filepath.Join(project, "bin", "skills"), log)
	writeScript(t, filepath.Join(project, "node_modules", ".bin", "skills"), log)

	bin := filepath.Join(tmp, "bin")
	writeScript(t, filepath.Join(bin, "npx"), log)
	writeScript(t, filepath.Join(bin, "npm"), log)
	writeScript(t, filepath.Join(bin, "node"), log, `[ "$1" = --version ] && { echo v`+skillsToolNode+`; exit 0; }`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("NOTTE_API_KEY", "dummy-test-key")

	t.Chdir(project)
	prevYes, prevUpgrade := yesFlag, skillAddUpgrade
	yesFlag, skillAddUpgrade = true, false
	t.Cleanup(func() { yesFlag, skillAddUpgrade = prevYes, prevUpgrade })

	c := &cobra.Command{}
	c.SetContext(context.Background())
	if err := runSkillAdd(c, nil); err != nil {
		t.Fatalf("skill add: %v", err)
	}

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(cache, "notte", "skills-tool", skillsToolVersion)
	runs, _ := filepath.Glob(filepath.Join(parent, "run-*"))
	if len(runs) != 0 {
		t.Errorf("the per-run install directory was not removed: %v", runs)
	}
	resolvedParent, _ := filepath.EvalSymlinks(parent)
	projectDir, _ := filepath.EvalSymlinks(project)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("programs run:\n%s\nwant npm, then node", strings.Join(lines, "\n"))
	}
	// npm|<install dir>|key=|ci ...
	npm := strings.Split(lines[0], "|")
	runDir := npm[1]
	if npm[0] != "npm" || filepath.Dir(runDir) != resolvedParent || !strings.HasPrefix(filepath.Base(runDir), "run-") ||
		npm[2] != "key=" || npm[3] != "ci --ignore-scripts --no-audit --no-fund --prefer-offline --loglevel=error" {
		t.Errorf("npm call = %q, want npm ci without NOTTE_API_KEY in a run-* directory of %s", lines[0], resolvedParent)
	}
	entry := filepath.Join(parent, filepath.Base(runDir), "node_modules", "skills", "bin", "cli.mjs")
	if want := "node|" + projectDir + "|key=|" + entry + " add " + skillSource + " -y"; lines[1] != want {
		t.Errorf("node call = %q, want %q", lines[1], want)
	}
}

// TestSkillsToolInstallsPerRun checks that each run installs the tool into its
// own directory, so a concurrent `npm ci` (which first deletes node_modules)
// cannot remove a tool another command is about to run, and that removing one
// run's installation leaves the other's in place.
func TestSkillsToolInstallsPerRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	log := filepath.Join(tmp, "calls.log")
	writeScript(t, filepath.Join(bin, "npm"), log, `mkdir -p node_modules/skills/bin && : > node_modules/skills/bin/cli.mjs`)
	writeScript(t, filepath.Join(bin, "node"), log, `[ "$1" = --version ] && { echo v`+skillsToolNode+`; exit 0; }`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "home", ".cache"))

	_, first, cleanFirst, err := installSkillsTool(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, second, cleanSecond, err := installSkillsTool(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanSecond()
	if first[0] == second[0] {
		t.Fatalf("two runs share the installation %s", first[0])
	}
	cleanFirst()
	if _, err := os.Stat(first[0]); !os.IsNotExist(err) {
		t.Errorf("cleanup left %s: %v", first[0], err)
	}
	if _, err := os.Stat(second[0]); err != nil {
		t.Errorf("removing the first run's installation affected the second: %v", err)
	}
}

// TestSkillsToolLockPinsEveryPackage guards the pinned install: npm ci only
// checks what the lockfile names, so every package needs a registry tarball
// and an integrity hash, and the tool must be the version the CLI documents.
func TestSkillsToolLockPinsEveryPackage(t *testing.T) {
	data, err := skillsToolFiles.ReadFile("skills_tool/package-lock.json")
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		LockfileVersion int `json:"lockfileVersion"`
		Packages        map[string]struct {
			Version   string `json:"version"`
			Resolved  string `json:"resolved"`
			Integrity string `json:"integrity"`
			Link      bool   `json:"link"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	if lock.LockfileVersion < 2 {
		t.Errorf("lockfileVersion %d does not record packages", lock.LockfileVersion)
	}
	if got := lock.Packages["node_modules/skills"].Version; got != skillsToolVersion {
		t.Errorf("lockfile pins skills %q, want %q", got, skillsToolVersion)
	}
	for name, pkg := range lock.Packages {
		if name == "" {
			continue
		}
		if pkg.Link || !strings.HasPrefix(pkg.Resolved, "https://registry.npmjs.org/") || !strings.HasPrefix(pkg.Integrity, "sha512-") {
			t.Errorf("%s is not pinned to a registry tarball by sha512: resolved %q integrity %q link %v",
				name, pkg.Resolved, pkg.Integrity, pkg.Link)
		}
	}

	manifest, err := skillsToolFiles.ReadFile("skills_tool/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(manifest, &pkg); err != nil {
		t.Fatal(err)
	}
	if len(pkg.Dependencies) != 1 || pkg.Dependencies["skills"] != skillsToolVersion {
		t.Errorf("package.json dependencies = %v, want only skills %s", pkg.Dependencies, skillsToolVersion)
	}
}

// TestSkillAddRefusesOldNode checks that a Node.js older than the skills
// tool's minimum fails with the version it needs, before npm or the tool run.
func TestSkillAddRefusesOldNode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts")
	}
	tmp := t.TempDir()
	log := filepath.Join(tmp, "calls.log")
	bin := filepath.Join(tmp, "bin")
	writeScript(t, filepath.Join(bin, "npm"), log)
	writeScript(t, filepath.Join(bin, "node"), log, `[ "$1" = --version ] && { echo v20.19.5; exit 0; }`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "home", ".cache"))
	t.Chdir(tmp)

	c := &cobra.Command{}
	c.SetContext(context.Background())
	err := runSkillRemove(c, nil)
	if err == nil || !strings.Contains(err.Error(), "needs Node.js "+skillsToolNode+" or later") || !strings.Contains(err.Error(), "v20.19.5") {
		t.Fatalf("skill remove on Node 20: got %v, want an error naming Node.js %s and v20.19.5", err, skillsToolNode)
	}
	if data, _ := os.ReadFile(log); len(data) > 0 {
		t.Errorf("programs ran on an unsupported Node.js:\n%s", data)
	}
}
