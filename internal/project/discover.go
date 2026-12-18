package project

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Function is one deployable unit found on disk.
type Function struct {
	// Name is the directory or file stem, and the identity used in
	// notte.toml. It never contains a function id: ids are per-environment,
	// so one in a filename would tie the tree to a single environment.
	Name string
	// Entrypoint is slash-separated and relative to the functions directory,
	// which is what the bundler takes.
	Entrypoint string
	// Dir reports the directory form, which can carry helpers and tests.
	Dir bool
	// Project is the function project the function belongs to, nil outside
	// any. Names are unique per project, as on the server.
	Project *Project
}

// ID names a function uniquely in the stack: its name, prefixed with its
// project's folder when it is in one. Two projects may each have a "report".
func (f Function) ID() string {
	if f.Project == nil {
		return f.Name
	}
	return f.Project.Dir + "/" + f.Name
}

// unitPath is the function's path under the functions directory, without
// main.py or .py: auth/bluesky, scrapers/report, quick.
func (f Function) unitPath() string {
	if f.Dir {
		return path.Dir(f.Entrypoint)
	}
	return strings.TrimSuffix(f.Entrypoint, ".py")
}

// projectDir is the function's project folder, "" outside any.
func (f Function) projectDir() string {
	if f.Project == nil {
		return ""
	}
	return f.Project.Dir
}

// Entrypoint filenames. The name of the file declares what a directory is,
// which keeps discovery to one rule and lets a connector's two roles live
// beside each other without a second reserved directory name.
const (
	// EntrypointName marks a plain function.
	//
	// Not function.py, which is redundant inside functions/<name>/; not
	// index.py, which is a JavaScript import; not route.py, since a Notte
	// function has exactly one run() and there is no route/handler split.
	EntrypointName = "main.py"
	// LoginEntrypoint and VerifierEntrypoint mark a managed-auth connector.
	// Both must be present: a connector is the pair, and the API deploys them
	// transactionally.
	LoginEntrypoint    = "login.py"
	VerifierEntrypoint = "verifier.py"
)

// Role is which half of a connector an entrypoint is.
type Role string

const (
	RoleLogin    Role = "login"
	RoleVerifier Role = "verifier"
)

// Connector is a managed-auth connector: two functions plus catalog metadata,
// deployed together.
type Connector struct {
	// Name is the directory name, and the catalog slug. Never the path: a
	// grouping directory such as functions/auth/ must not leak into a slug
	// that is globally unique across the catalog.
	Name string
	// Dir is slash-separated and relative to the functions directory.
	Dir string
	// Login and Verifier are entrypoints, in the form the bundler takes.
	Login    string
	Verifier string
	// Project is the function project the connector is in, nil outside any.
	Project *Project
}

// Entrypoints returns the connector's two roles in a stable order.
func (c Connector) Entrypoints() []struct {
	Role       Role
	Entrypoint string
} {
	return []struct {
		Role       Role
		Entrypoint string
	}{
		{RoleLogin, c.Login},
		{RoleVerifier, c.Verifier},
	}
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Discover finds every function and connector under the functions directory.
//
// The rule is one sentence, and it is depth-independent: any directory whose
// name does not start with an underscore is a function if it contains main.py,
// or a connector if it contains login.py and verifier.py. A bare <name>.py is
// a single-file function.
//
// Depth-independence is what lets grouping be a convention rather than a rule.
// functions/bluesky/ and functions/auth/bluesky/ both work, so a project can
// stay flat while it is small and group when it is not, without the CLI
// reserving a directory name or anyone migrating.
//
// A folder holding a project.toml is a function project: everything under it
// belongs to that project, a <name>.py directly in it is a single-file
// function as at the top level, and function names only need to be unique
// within it.
func Discover(cfg *Config) ([]Function, error) {
	functions, _, err := DiscoverAll(cfg)
	return functions, err
}

// DiscoverAll returns functions and connectors together.
func DiscoverAll(cfg *Config) ([]Function, []Connector, error) {
	root := cfg.FunctionsPath()
	var functions []Function
	var connectors []Connector

	// functions/project.toml is the settings file of a single-file function
	// functions/project.py, which predates projects. Without one, it is a
	// marker in the wrong place.
	_, markerErr := os.Stat(path.Join(root, ProjectMarker))
	_, projectPyErr := os.Stat(path.Join(root, strings.TrimSuffix(ProjectMarker, ".toml")+".py"))
	if markerErr == nil && projectPyErr != nil {
		return nil, nil, fmt.Errorf("%s/%s: the functions directory itself cannot be a project; put %s in a folder under it",
			cfg.Project.FunctionsDir, ProjectMarker, ProjectMarker)
	}
	w := walker{root: root, cfg: cfg, functions: &functions, connectors: &connectors, projectNames: map[string]string{}}
	if err := w.walk("", nil); err != nil {
		return nil, nil, err
	}

	sort.Slice(functions, func(i, j int) bool { return functions[i].ID() < functions[j].ID() })
	sort.Slice(connectors, func(i, j int) bool { return connectors[i].Name < connectors[j].Name })

	if err := checkDuplicateNames(functions, connectors); err != nil {
		return nil, nil, err
	}
	if err := checkUnknownConfig(cfg, functions, connectors); err != nil {
		return nil, nil, err
	}
	return functions, connectors, nil
}

type walker struct {
	root       string
	cfg        *Config
	functions  *[]Function
	connectors *[]Connector
	// projectNames maps a lowercased project name to its folder. The API
	// matches names ignoring case, so two folders naming one project would
	// deploy into the same one.
	projectNames map[string]string
}

// walk descends until it finds a unit, then stops. A directory that is a
// function or a connector is not searched further: its subdirectories are its
// own helpers, not more units.
func (w walker) walk(rel string, proj *Project) error {
	root, cfg, functions, connectors := w.root, w.cfg, w.functions, w.connectors
	entries, err := os.ReadDir(path.Join(root, rel))
	if err != nil {
		return fmt.Errorf("read %s: %w", path.Join(cfg.Project.FunctionsDir, rel), err)
	}
	// A bare <name>.py is a function at the top of the tree and at the top of
	// a project, which is a tree of its own.
	topLevel := rel == "" || (proj != nil && rel == proj.Dir)

	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			continue
		}
		child := path.Join(rel, name)

		if !e.IsDir() {
			// A bare .py is a single-file function only at the top level.
			// Deeper down it belongs to whatever contains it — a helper inside
			// a unit, or loose Python inside a directory that has not been
			// finished. Reading those as functions would make an unfinished
			// directory look populated and deploy its helpers.
			if !topLevel || !strings.HasSuffix(name, ".py") || IsTestFile(name) {
				continue
			}
			stem := strings.TrimSuffix(name, ".py")
			if err := validateName(stem); err != nil {
				return err
			}
			// Its settings file would be project.toml, the project's own.
			if proj != nil && name == strings.TrimSuffix(ProjectMarker, ".toml")+".py" {
				return fmt.Errorf("%s: a function at the top of a project cannot be named %q, whose settings file would be the project's %s; rename it",
					child, strings.TrimSuffix(name, ".py"), ProjectMarker)
			}
			*functions = append(*functions, Function{Name: stem, Entrypoint: child, Project: proj})
			continue
		}

		// The marker is read first: at a project's top, login.py alone is a
		// single-file function, not half a connector.
		childProj, err := loadProject(root, child)
		if err != nil {
			return err
		}
		kind := unitNone
		if childProj == nil {
			if kind, err = classify(root, child); err != nil {
				return err
			}
		} else {
			if isUnit(root, child) {
				return fmt.Errorf("%s has %s but is itself a function or connector; a project is a folder of them",
					child, ProjectMarker)
			}
			if proj != nil {
				return fmt.Errorf("%s/%s is inside the project %s (%s/%s); projects cannot be nested",
					child, ProjectMarker, proj.Name, proj.Dir, ProjectMarker)
			}
			key := strings.ToLower(childProj.Name)
			if prev, dup := w.projectNames[key]; dup {
				return fmt.Errorf("%s and %s both name the project %q; project names are unique ignoring case",
					path.Join(prev, ProjectMarker), path.Join(child, ProjectMarker), childProj.Name)
			}
			w.projectNames[key] = child
		}

		switch kind {
		case unitFunction:
			if err := validateName(name); err != nil {
				return err
			}
			*functions = append(*functions, Function{
				Name: name, Entrypoint: path.Join(child, EntrypointName), Dir: true, Project: proj,
			})
		case unitConnector:
			if err := validateName(name); err != nil {
				return err
			}
			*connectors = append(*connectors, Connector{
				Name:     name,
				Dir:      child,
				Login:    path.Join(child, LoginEntrypoint),
				Verifier: path.Join(child, VerifierEntrypoint),
				Project:  proj,
			})
		default:
			// Not a unit itself, so it may be a grouping directory. Depth
			// independence means such a directory has to be searched rather
			// than rejected — but a grouping directory holds units, not loose
			// Python. One with .py files and nothing beneath it is an
			// unfinished unit, and skipping it silently would deploy nothing
			// and say nothing.
			before := len(*functions) + len(*connectors)
			next := proj
			if childProj != nil {
				next = childProj
			}
			if err := w.walk(child, next); err != nil {
				return err
			}
			if len(*functions)+len(*connectors) == before && childProj == nil && containsPython(root, child) {
				return fmt.Errorf(
					"%s has Python files but no %s, and no %s/%s pair — "+
						"add an entrypoint, or rename it to _%s if it is shared code",
					child, EntrypointName, LoginEntrypoint, VerifierEntrypoint, name)
			}
		}
	}
	return nil
}

// containsPython reports whether a directory holds .py files directly,
// which is what separates an unfinished unit from a grouping directory.
func containsPython(root, rel string) bool {
	entries, err := os.ReadDir(path.Join(root, rel))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".py") && e.Name() != "__init__.py" {
			return true
		}
	}
	return false
}

type unitKind int

const (
	unitNone unitKind = iota
	unitFunction
	unitConnector
)

// isUnit reports whether a directory has a function's or a connector's
// entrypoints, without classify's errors for half a connector.
func isUnit(root, rel string) bool {
	has := func(name string) bool {
		_, err := os.Stat(path.Join(root, rel, name))
		return err == nil
	}
	return has(EntrypointName) || (has(LoginEntrypoint) && has(VerifierEntrypoint))
}

// classify decides what a directory is from the entrypoints it contains.
//
// Half a connector is an error rather than a grouping directory: someone who
// wrote login.py and not verifier.py has an unfinished connector, and silently
// treating it as a folder deploys neither and says nothing.
func classify(root, rel string) (unitKind, error) {
	has := func(name string) bool {
		_, err := os.Stat(path.Join(root, rel, name))
		return err == nil
	}

	main, login, verifier := has(EntrypointName), has(LoginEntrypoint), has(VerifierEntrypoint)

	switch {
	case main && (login || verifier):
		return unitNone, fmt.Errorf("%s has both %s and a connector entrypoint; it must be one or the other", rel, EntrypointName)
	case main:
		return unitFunction, nil
	case login && verifier:
		return unitConnector, nil
	case login:
		return unitNone, fmt.Errorf("%s has %s but no %s — a connector needs both, and they deploy together",
			rel, LoginEntrypoint, VerifierEntrypoint)
	case verifier:
		return unitNone, fmt.Errorf("%s has %s but no %s — a connector needs both, and they deploy together",
			rel, VerifierEntrypoint, LoginEntrypoint)
	}
	return unitNone, nil
}

// checkDuplicateNames rejects two units claiming one name.
//
// Grouping directories make this reachable: functions/a/report/ and
// functions/b/report/ both deploy as "report". A name only has to be unique
// within its function project, as on the server, so two projects may each
// have a "report". A connector's name is a catalog slug, unique across every
// workspace, so connectors are also checked against each other everywhere.
func checkDuplicateNames(functions []Function, connectors []Connector) error {
	seen := map[[2]string]string{}
	claim := func(projectDir, name, where string) error {
		key := [2]string{projectDir, name}
		if prev, dup := seen[key]; dup {
			if projectDir != "" {
				return fmt.Errorf("%s and %s both deploy as %q in the project in %s; rename one", prev, where, name, projectDir)
			}
			return fmt.Errorf("%s and %s both deploy as %q; rename one", prev, where, name)
		}
		seen[key] = where
		return nil
	}
	for _, f := range functions {
		if err := claim(f.projectDir(), f.Name, f.Entrypoint); err != nil {
			return err
		}
	}
	slugs := map[string]string{}
	for _, c := range connectors {
		dir := ""
		if c.Project != nil {
			dir = c.Project.Dir
		}
		if err := claim(dir, c.Name, c.Dir); err != nil {
			return err
		}
		if prev, dup := slugs[c.Name]; dup {
			return fmt.Errorf("%s and %s are both the connector %q; a connector name is unique across the catalog", prev, c.Dir, c.Name)
		}
		slugs[c.Name] = c.Dir
	}
	return nil
}

func validateName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("function name %q must be lowercase alphanumeric with underscores or dashes", name)
	}
	return nil
}

// checkUnknownConfig rejects a [functions.x] or [connectors.x] block with no
// unit x.
//
// Almost always a typo or a rename, and the symptom otherwise is a cron or a
// catalog description that silently never applies.
func checkUnknownConfig(cfg *Config, functions []Function, connectors []Connector) error {
	haveFn := make(map[string]bool, len(functions))
	// The settings file each function in a project would use, by name. A name
	// may be in several projects.
	inProject := map[string][]string{}
	for _, f := range functions {
		if f.Project == nil {
			haveFn[f.Name] = true
		} else {
			inProject[f.Name] = append(inProject[f.Name], cfg.relative(cfg.sidecarPath(f)))
		}
	}
	haveConn := make(map[string]bool, len(connectors))
	for _, c := range connectors {
		haveConn[c.Name] = true
	}

	var problems []string
	var unknown []string
	var projectBlocks []string
	for name := range cfg.Functions {
		switch {
		case haveFn[name]:
		case len(inProject[name]) > 0:
			// Names repeat across projects, so a block keyed by name alone
			// cannot say which function it means.
			projectBlocks = append(projectBlocks, fmt.Sprintf("[functions.%s] (move it to %s)",
				name, strings.Join(inProject[name], " or ")))
		default:
			unknown = append(unknown, name)
		}
	}
	sort.Strings(projectBlocks)
	if len(projectBlocks) > 0 {
		problems = append(problems, fmt.Sprintf("configures function(s) inside a project, which only a settings file beside the code can: %s",
			strings.Join(projectBlocks, ", ")))
	}
	// Sidecars need no such check: one lives inside the unit it configures, so
	// it cannot name a unit that does not exist.
	sort.Strings(unknown)
	if len(unknown) > 0 {
		problems = append(problems, fmt.Sprintf("configures function(s) that do not exist: %s", strings.Join(unknown, ", ")))
	}

	unknown = nil
	for name := range cfg.Connectors {
		if !haveConn[name] {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	if len(unknown) > 0 {
		problems = append(problems, fmt.Sprintf("configures connector(s) that do not exist: %s", strings.Join(unknown, ", ")))
	}

	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%s %s", ConfigName, strings.Join(problems, "; "))
}

// IsTestFile reports whether a path is a test, which is never bundled.
func IsTestFile(p string) bool {
	base := path.Base(p)
	return strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")
}

// Select filters functions by a target: a name, a glob, a path, or "all".
//
// A bare name or glob matches function names, in every project. A target with
// a slash matches a function's ID (scrapers/report, or a glob such as
// scrapers/*) or its path under the functions directory (auth/bluesky,
// scrapers/report/main.py). A path may start with the functions directory
// itself, so shell completion on the tree works.
func Select(functions []Function, target, functionsDir string) ([]Function, error) {
	out, err := selectFunctions(functions, target, functionsDir)
	if err != nil || len(out) > 0 || target == "" || target == "all" {
		return out, err
	}
	return nil, noMatch(target, functionsDir, functions, nil)
}

// SelectUnits filters functions and connectors by one target. A target only
// has to match one kind: `notte stack deploy bluesky` deploys the connector
// bluesky in a stack that also has functions.
//
// A connector matches by its directory name or a glob of it, or by its path
// under the functions directory (auth/bluesky, auth/bluesky/login.py).
func SelectUnits(functions []Function, connectors []Connector, target, functionsDir string) ([]Function, []Connector, error) {
	if target == "" || target == "all" {
		return functions, connectors, nil
	}
	fns, err := selectFunctions(functions, target, functionsDir)
	if err != nil {
		return nil, nil, err
	}
	conns, err := selectConnectors(connectors, target, functionsDir)
	if err != nil {
		return nil, nil, err
	}
	if len(fns) == 0 && len(conns) == 0 {
		return nil, nil, noMatch(target, functionsDir, functions, connectors)
	}
	return fns, conns, nil
}

func selectConnectors(connectors []Connector, target, functionsDir string) ([]Connector, error) {
	raw := filepath.ToSlash(target)
	isPath := strings.Contains(raw, "/") || strings.HasSuffix(raw, ".py")
	clean := strings.Trim(path.Clean(raw), "/")
	if dir := path.Clean(filepath.ToSlash(functionsDir)); functionsDir != "" {
		clean = strings.TrimPrefix(clean, dir+"/")
	}
	for _, role := range []string{"/" + LoginEntrypoint, "/" + VerifierEntrypoint} {
		clean = strings.TrimSuffix(clean, role)
	}
	var out []Connector
	for _, c := range connectors {
		subject := c.Name
		if isPath {
			subject = c.Dir
		}
		ok, err := path.Match(clean, subject)
		if err != nil {
			return nil, fmt.Errorf("invalid pattern %q: %w", target, err)
		}
		if ok || subject == clean {
			out = append(out, c)
		}
	}
	return out, nil
}

func noMatch(target, functionsDir string, functions []Function, connectors []Connector) error {
	names := make([]string, 0, len(functions)+len(connectors))
	for _, f := range functions {
		names = append(names, f.ID())
	}
	for _, c := range connectors {
		names = append(names, c.Name+" (connector)")
	}
	shown := filepath.ToSlash(target)
	if dir := path.Clean(filepath.ToSlash(functionsDir)); functionsDir != "" {
		shown = strings.TrimPrefix(strings.Trim(path.Clean(shown), "/"), dir+"/")
	}
	shown = strings.TrimSuffix(strings.TrimSuffix(shown, "/"+EntrypointName), ".py")
	what := "function"
	if len(connectors) > 0 {
		what = "function or connector"
	}
	return fmt.Errorf("no %s matches %q (have: %s)", what, shown, strings.Join(names, ", "))
}

// selectFunctions is Select without the error for an empty result.
func selectFunctions(functions []Function, target, functionsDir string) ([]Function, error) {
	if target == "" || target == "all" {
		return functions, nil
	}
	raw := filepath.ToSlash(target)
	// Typed as a path (a slash, or a .py file), it is a path or an ID even
	// once cleaned: ./report.py and functions/report mean the report at the
	// top, never every project's report.
	isPath := strings.Contains(raw, "/") || strings.HasSuffix(raw, ".py")
	unit := func(s string) string {
		return strings.TrimSuffix(strings.TrimSuffix(s, "/"+EntrypointName), ".py")
	}
	asTyped := unit(strings.Trim(path.Clean(raw), "/"))
	target = asTyped
	if dir := path.Clean(filepath.ToSlash(functionsDir)); functionsDir != "" {
		target = strings.TrimPrefix(target, dir+"/")
	}

	var out []Function
	if isPath {
		// Literal IDs and paths first, so a folder name such as a[1] is not
		// read as a pattern. The target as typed may be an ID that begins
		// with the functions directory's name; refuse rather than guess.
		var literal, typed []Function
		for _, f := range functions {
			if f.ID() == target || f.unitPath() == target {
				literal = append(literal, f)
			}
			if asTyped != target && f.ID() == asTyped {
				typed = append(typed, f)
			}
		}
		if len(literal) > 0 && len(typed) > 0 {
			return nil, fmt.Errorf("%q names both %s and %s; use the other's ID or a longer path",
				raw, typed[0].Entrypoint, literal[0].Entrypoint)
		}
		if out = append(literal, typed...); len(out) > 0 {
			return out, nil
		}
	}
	for _, f := range functions {
		var ok bool
		var err error
		if !isPath {
			ok, err = path.Match(target, f.Name)
		} else if ok, err = path.Match(target, f.ID()); err == nil && !ok {
			ok, err = path.Match(target, f.unitPath())
		}
		if err != nil {
			return nil, fmt.Errorf("invalid pattern %q: %w", target, err)
		}
		if ok {
			out = append(out, f)
		}
	}
	return out, nil
}

// Sources lists every .py file the functions directory contributes, excluding
// tests. Used to report what a shared-module edit would touch.
func Sources(fsys fs.FS) ([]string, error) {
	var out []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".py") || IsTestFile(p) {
			return nil
		}
		out = append(out, p)
		return nil
	})
	sort.Strings(out)
	return out, err
}
