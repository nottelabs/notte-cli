package cmd

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/bundle"
	"github.com/nottelabs/notte-cli/internal/auth"
	"github.com/nottelabs/notte-cli/internal/project"
	"github.com/nottelabs/notte-cli/internal/pyenv"
)

var stackCheckCmd = &cobra.Command{
	Use:   "check [target]",
	Short: "Build and validate every function and connector, writing nothing remote",
	Long: `Bundle each function, then check the result against the runtime's own
rules: its import allowlist, the script contract, and a type check.

A managed-auth connector (a directory with login.py and verifier.py) is
checked the same way, role by role, plus the connector contract: run(session_id:
str) returning LoginResult or VerifierResult. Its connector.toml is checked
against the catalog's limits.

Writes nothing to the API, so it is safe as a CI gate. Target may be a name, a
glob, a path, or "all".`,
	Args: cobra.MaximumNArgs(1),
	RunE: runStackCheck,
}

func init() { stackCmd.AddCommand(stackCheckCmd) }

// checked is one function's or connector's outcome.
type checked struct {
	// Kind is "connector" for a connector, empty for a function.
	Kind string `json:"kind,omitempty"`
	// Slug is a connector's catalog slug.
	Slug       string   `json:"slug,omitempty"`
	Name       string   `json:"name"`
	Entrypoint string   `json:"entrypoint"`
	Sources    []string `json:"sources"`
	// ContentSHA256 is a connector's bundle digest without its revision.
	ContentSHA256  string   `json:"content_sha256,omitempty"`
	SourceSHA256   string   `json:"source_sha256"`
	ArtifactSHA256 string   `json:"artifact_sha256"`
	Scenarios      int      `json:"scenarios"`
	Problems       []string `json:"problems,omitempty"`
}

func runStackCheck(cmd *cobra.Command, args []string) error {
	target := ""
	if len(args) == 1 {
		target = args[0]
	}
	cfg, selected, connectors, err := selectStack(target)
	if err != nil {
		return err
	}
	prep, err := prepareStack(cmd, cfg, selected, connectors)
	if err != nil {
		return err
	}
	reportChecked(prep.results, prep.failed)
	if prep.failed > 0 {
		return fmt.Errorf("%d of %d %s failed", prep.failed, len(prep.results), unitNoun(prep))
	}
	return nil
}

// unitNoun names what a stack holds, for a count.
func unitNoun(prep *prepared) string {
	if len(prep.connectors) == 0 {
		return "function(s)"
	}
	if len(prep.selected) == 0 {
		return "connector(s)"
	}
	return "function(s) and connector(s)"
}

// prepared is the outcome of bundling and validating a stack. deploy runs the
// same pipeline before it uploads anything, so the two can never disagree
// about whether a function is deployable.
type prepared struct {
	cfg      *project.Config
	target   *stackTarget
	selected []project.Function
	// config is each unit's resolved configuration, central or sidecar. Held
	// once so no caller reaches back into cfg.Functions and silently ignores a
	// sidecar.
	config    map[string]project.FunctionConfig
	artifacts map[string]*bundle.Result
	results   []checked
	failed    int

	// connectors are the selected connectors, with their configuration and
	// both roles' artifacts keyed by the connector's directory.
	connectors    []project.Connector
	connConfig    map[string]project.ConnectorConfig
	connArtifacts map[string]map[project.Role]*bundle.Result
}

// selectStack loads the stack and the functions and connectors a target
// selects.
func selectStack(target string) (*project.Config, []project.Function, []project.Connector, error) {
	cfg, err := loadStack()
	if err != nil {
		return nil, nil, nil, err
	}
	functions, connectors, err := project.DiscoverAll(cfg)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := checkSlugs(cfg, connectors); err != nil {
		return nil, nil, nil, err
	}
	selected, conns, err := project.SelectUnits(functions, connectors, target, cfg.Project.FunctionsDir)
	if err != nil {
		return nil, nil, nil, err
	}
	return cfg, selected, conns, nil
}

// prepareStack bundles and validates the selected functions and connectors
// of a stack.
func prepareStack(cmd *cobra.Command, cfg *project.Config, selected []project.Function, connectors []project.Connector) (*prepared, error) {
	// Bundling comes first because it needs nothing external. A syntax or
	// layout problem is reported without ever touching the network.
	unitConfig := make(map[string]project.FunctionConfig, len(selected))
	for _, fn := range selected {
		fc, err := cfg.FunctionConfigFor(fn)
		if err != nil {
			return nil, err
		}
		unitConfig[fn.ID()] = fc
	}

	fsys := os.DirFS(cfg.FunctionsPath())
	results := make([]checked, 0, len(selected))
	artifacts := map[string]*bundle.Result{}
	failed := 0

	for _, fn := range selected {
		res, err := bundle.Bundle(fsys, fn.Entrypoint, bundle.Options{
			Header: bundleHeader(fn.ID()),
		})
		if err != nil {
			results = append(results, checked{Name: fn.ID(), Entrypoint: fn.Entrypoint, Problems: []string{err.Error()}})
			failed++
			continue
		}
		artifacts[fn.ID()] = res
		results = append(results, checked{
			Name: fn.ID(), Entrypoint: fn.Entrypoint, Sources: res.Sources,
			SourceSHA256: res.SourceSHA256, ArtifactSHA256: res.ArtifactSHA256,
		})
	}

	// Connectors are configured and bundled here too, for the same reason.
	connChecks, err := bundleConnectors(cfg, connectors)
	if err != nil {
		return nil, err
	}

	// Everything below needs the runtime's description of itself, and there is
	// no local copy of it to fall back on — that is the point.
	dest, err := resolveStackTarget(cfg)
	if err != nil {
		return nil, err
	}
	// Imports come from the sources rather than the artifacts: a function that
	// failed to bundle above still needs its dependencies present, or every
	// later diagnostic is a spurious unresolved-import.
	imports, err := sourceImports(cfg)
	if err != nil {
		return nil, err
	}
	buildDir := cfg.StatePath("build", dest.Env)
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return nil, err
	}

	// The functions' runtime is only asked when there are functions to check.
	// A stack of connectors runs entirely on the connector runtime, and must
	// not fail because the other runner is down; its shared code is checked
	// inside each role's artifact, against the runtime that runs it.
	var health *pyenv.Health
	var tc *pyenv.Toolchain
	venv := cfg.StatePath("venv")
	sourceProblems := map[string][]string{}
	if len(selected) == 0 && len(connectors) > 0 {
		if tc, err = pyenv.FindToolchain(); err != nil {
			return nil, err
		}
	} else {
		if health, tc, err = stackRuntime(cmd, dest); err != nil {
			return nil, err
		}
		sync, err := pyenv.Sync(cmd.Context(), tc, pyenv.SyncRequest{
			VenvDir: venv, Health: health, Imports: imports,
		})
		if err != nil {
			return nil, err
		}
		reportEnvironment(sync)

		// The sources are checked as well as the artifacts, and not only for
		// tidiness: a module under _shared/ that no function imports appears in no
		// artifact, so checking artifacts alone would never look at it. Source
		// diagnostics also land on the real file directly, with no map in between.
		// Connectors run on another SDK than functions, so their directories are
		// checked against their own runtime, never against this one.
		_, allConnectors, err := project.DiscoverAll(cfg)
		if err != nil {
			return nil, err
		}
		var connectorDirs []string
		for _, c := range allConnectors {
			connectorDirs = append(connectorDirs, path.Join(filepath.ToSlash(cfg.Project.FunctionsDir), c.Dir)+"/")
		}
		srcRes, err := pyenv.TypeCheckExcluding(cmd.Context(), tc, cfg.Root, venv, []string{cfg.Project.FunctionsDir}, connectorDirs)
		if err != nil {
			return nil, err
		}
		if broken := srcRes.Misconfigured(health); len(broken) > 0 {
			return nil, environmentBrokenError(venv, broken)
		}
		for _, d := range srcRes.Diagnostics {
			owner := functionOwning(d.Path, selected, cfg.Project.FunctionsDir)
			sourceProblems[owner] = append(sourceProblems[owner],
				fmt.Sprintf("%s:%d: %s [%s]", d.Path, d.Line, d.Message, d.Rule))
		}
	}

	byName := map[string]project.Function{}
	for _, fn := range selected {
		byName[fn.ID()] = fn
	}

	for i := range results {
		res, ok := artifacts[results[i].Name]
		if !ok {
			continue
		}
		fn := byName[results[i].Name]
		// A project's artifacts go under projects/, a directory of their own:
		// an ID's slash becomes a directory, which must never be a path an
		// artifact outside projects (<name>.py) already uses.
		artifactPath := filepath.Join(buildDir, filepath.FromSlash(results[i].Name)+".py")
		if fn.Project != nil {
			artifactPath = filepath.Join(buildDir, "projects", filepath.FromSlash(results[i].Name)+".py")
		}
		if err := os.MkdirAll(filepath.Dir(artifactPath), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(artifactPath, []byte(res.Code), 0o644); err != nil {
			return nil, err
		}

		verdict, err := pyenv.Validate(cmd.Context(), venv, health, res.Code)
		if err != nil {
			return nil, err
		}
		results[i].Problems = append(results[i].Problems, verdict.Errors...)

		// run()'s parameters are known now, so a cron_variables typo is caught
		// here rather than at 09:00 on a Sunday when the schedule fires.
		params := make([]project.Param, 0, len(verdict.Variables))
		for _, v := range verdict.Variables {
			params = append(params, project.Param{Name: v.Name, HasDefault: v.Default != nil})
		}
		results[i].Problems = append(results[i].Problems,
			unitConfig[results[i].Name].ScheduleProblems(results[i].Name, params)...)

		// Scenarios are validated, never executed. Running them means real
		// invocations against live sites — cloud browser sessions for a
		// quarter of a corpus like marketplace's — so the gate that would do
		// that is a separate decision. Checking that a payload names
		// parameters run() actually takes costs nothing and catches the typo
		// that would otherwise surface as a failed invocation.
		// Only a directory function has its own tests/ directory. The folder
		// around a single-file function is shared with its neighbours.
		var scenarios []project.Scenario
		if fn.Dir {
			if scenarios, err = project.LoadScenarios(cfg, path.Dir(fn.Entrypoint)); err != nil {
				return nil, err
			}
		}
		results[i].Scenarios = len(scenarios)
		for _, sc := range scenarios {
			results[i].Problems = append(results[i].Problems, sc.Problems(params)...)
		}

		rel, err := filepath.Rel(cfg.Root, artifactPath)
		if err != nil {
			rel = artifactPath
		}
		tyRes, err := pyenv.TypeCheck(cmd.Context(), tc, cfg.Root, venv, []string{rel})
		if err != nil {
			return nil, err
		}
		// An unresolved import of something the runtime ships means the venv
		// is wrong, not the code. Blaming the file would send someone to fix
		// something that is fine.
		if broken := tyRes.Misconfigured(health); len(broken) > 0 {
			return nil, environmentBrokenError(venv, broken)
		}
		for _, d := range tyRes.Diagnostics {
			results[i].Problems = append(results[i].Problems, mapDiagnostic(res, d))
		}
		results[i].Problems = append(results[i].Problems, sourceProblems[results[i].Name]...)
		if len(results[i].Problems) > 0 {
			failed++
		}
	}

	prep := &prepared{
		cfg: cfg, target: dest, selected: selected, config: unitConfig, artifacts: artifacts,
		connectors: connectors,
	}
	connResults, err := checkConnectors(cmd, prep, connChecks, imports, tc, buildDir, sourceProblems)
	if err != nil {
		return nil, err
	}
	for _, r := range connResults {
		results = append(results, r)
		if len(r.Problems) > 0 {
			failed++
		}
	}

	// Diagnostics in shared code belong to no single function. Reporting them
	// under whichever function happened to import it would be arbitrary, and
	// dropping them would hide the case this whole pass exists for.
	if shared := sourceProblems[""]; len(shared) > 0 {
		failed++
		results = append(results, checked{Name: "(shared)", Problems: shared})
	}

	prep.results, prep.failed = results, failed
	return prep, nil
}

// mapDiagnostic rewrites an artifact location back to the source it came from.
//
// Without this a report points into a concatenated file, and the reader has to
// work out which module line 612 belonged to.
func mapDiagnostic(res *bundle.Result, d pyenv.Diagnostic) string {
	if path, line, ok := res.Map.Lookup(d.Line); ok {
		return fmt.Sprintf("%s:%d: %s [%s]", path, line, d.Message, d.Rule)
	}
	return fmt.Sprintf("(generated):%d: %s [%s]", d.Line, d.Message, d.Rule)
}

// functionOwning maps a source path to the function whose directory contains
// it, or "" for shared code that belongs to none. Returns the function's ID.
func functionOwning(file string, functions []project.Function, functionsDir string) string {
	rel := strings.TrimPrefix(filepath.ToSlash(file), functionsDir+"/")
	for _, f := range functions {
		// The entrypoint's directory, not the name: a function in a grouping
		// folder or a project is not at the top of the tree.
		if f.Dir && strings.HasPrefix(rel, path.Dir(f.Entrypoint)+"/") {
			return f.ID()
		}
		if !f.Dir && rel == f.Entrypoint {
			return f.ID()
		}
	}
	return ""
}

// environmentBrokenError covers the one check failure that is about the
// environment rather than the code: ty could not resolve a package the runtime
// reports as installed, so the venv is wrong, not the function.
//
// It names --force specifically. A plain sync would reuse the environment,
// because the stamp records what it was built from and still matches — so the
// obvious advice is the advice that does nothing. --force rebuilds the
// connector environment as well as the functions', so the advice holds for
// either.
func environmentBrokenError(venv string, broken []string) error {
	return fmt.Errorf(
		"the environment in %s cannot resolve %s, which the runtime reports as installed.\n"+
			"  the environment is wrong, not your code — rebuild it with:\n"+
			"      notte stack sync --force",
		venv, strings.Join(broken, ", "))
}

func bundleHeader(name string) string {
	return fmt.Sprintf("# generated by notte from the %q stack function — do not edit", name)
}

func reportEnvironment(sync *pyenv.SyncResult) {
	verb := "built"
	if sync.Reused {
		verb = "reused"
	}
	PrintInfo(fmt.Sprintf("environment %s (Python %s, %d package(s))", verb, sync.Python, len(sync.Installed)))

	// Allowed but absent from the image: passes upload validation, then dies
	// on ModuleNotFoundError mid-run. Nothing else makes this visible.
	if len(sync.AllowedButMissing) > 0 {
		PrintInfo("  warning: the runtime allows but does not ship: " +
			strings.Join(sync.AllowedButMissing, ", "))
	}
	if len(sync.NotAllowed) > 0 {
		PrintInfo("  warning: not available at run time: " + strings.Join(sync.NotAllowed, ", "))
	}
}

func reportChecked(results []checked, failed int) {
	if IsJSONOutput() {
		_ = GetFormatter().Print(map[string]any{"functions": results, "failed": failed})
		return
	}
	for _, r := range results {
		if r.Kind == "connector" {
			reportCheckedConnector(r)
			continue
		}
		if len(r.Problems) == 0 {
			scenarios := ""
			if r.Scenarios > 0 {
				scenarios = fmt.Sprintf("  %d scenario(s)", r.Scenarios)
			}
			PrintInfo(fmt.Sprintf("  ok   %-24s %d source(s)  %s%s",
				r.Name, len(r.Sources), short(r.ArtifactSHA256), scenarios))
			continue
		}
		PrintInfo(fmt.Sprintf("  FAIL %s", r.Name))
		for _, p := range r.Problems {
			PrintInfo("         " + p)
		}
	}
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// envName is the label used before a target has been resolved.
//
// It must describe the endpoint actually being written to. Defaulting to
// "prod" while NOTTE_API_URL points at staging would file staging function ids
// under the prod key, and the next real prod deploy would then update whatever
// id happened to be there — the exact confusion the per-environment lock
// exists to prevent.
//
// An explicit --env wins, since a project that declares environments has said
// what it means by them. Otherwise the label is derived from the resolved API
// URL using the same mapping the keyring already uses, so the two agree.
func envName() string {
	if stackEnv != "" {
		return stackEnv
	}
	return auth.ResolveEnvLabel(auth.GetCurrentAPIURL())
}

// stackRuntime fetches the runtime's report from the environment being
// targeted, not from whatever endpoint is ambient.
func stackRuntime(cmd *cobra.Command, target *stackTarget) (*pyenv.Health, *pyenv.Toolchain, error) {
	tc, err := pyenv.FindToolchain()
	if err != nil {
		return nil, nil, err
	}
	client := target.client
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	health, err := pyenv.FetchHealth(ctx, client.HTTPClient(), client.BaseURL(), client.APIKey())
	if err != nil {
		return nil, nil, err
	}
	if !health.Complete() {
		return nil, nil, fmt.Errorf(
			"the function runtime reported %q, so its package list is unavailable: %s\n"+
				"  this is normal between an API deploy and a runner rebuild; try again shortly",
			health.Status, health.Error)
	}
	return health, tc, nil
}
