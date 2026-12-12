package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/connector"
	"github.com/nottelabs/notte-cli/internal/project"
	"github.com/nottelabs/notte-cli/internal/pyenv"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

// The refusal says which environment is ahead, by how much, and the two ways
// out, naming the file the adoption key goes in.
func TestStaleRefusalNamesTheWayOut(t *testing.T) {
	c := project.Connector{Name: "opentable_restaurants", Dir: "opentable_restaurants"}
	cc := project.ConnectorConfig{Source: "functions/opentable_restaurants/connector.toml"}
	msg := explainPlanError(&connector.StaleError{Slug: "opentable-restaurants", Remote: 9, Known: 3}, c, cc, "staging")
	for _, want := range []string{
		"staging holds revision 9", "knows revision 3", project.LockName,
		"set revision = 9 in functions/opentable_restaurants/connector.toml",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in:\n%s", want, msg)
		}
	}
	central := explainPlanError(&connector.StaleError{Remote: 2}, project.Connector{Name: "x"}, project.ConnectorConfig{}, "dev")
	if !strings.Contains(central, "[connectors.x] in notte.toml") {
		t.Errorf("a central block should be named: %s", central)
	}
}

// A connector the environment already holds is recorded without a write, and
// recording it again changes nothing.
func TestAdoptUnchangedRecordsTheRemoteRevision(t *testing.T) {
	root := t.TempDir()
	lock := &project.Lock{Version: project.LockVersion}
	plan := &connector.Plan{
		Bundle: connector.Bundle{Revision: 24}, BundleSHA256: "b", ContentSHA256: "c",
		Preview: &connector.ImportResult{Action: "no_change"},
	}
	writing := &connector.Plan{Bundle: connector.Bundle{Revision: 5}, Preview: &connector.ImportResult{Action: "update"}}
	conns := []*connPlan{{slug: "bluesky", plan: plan}, {slug: "zillow", plan: writing}}
	if err := adoptUnchanged(conns, lock, "prod", root); err != nil {
		t.Fatal(err)
	}
	st, ok := lock.ConnectorState("bluesky", "prod")
	if !ok || st.Revision != 24 || st.ContentSHA256 != "c" {
		t.Fatalf("bluesky = %+v %v", st, ok)
	}
	if _, ok := lock.ConnectorState("zillow", "prod"); ok {
		t.Fatal("a connector about to be written is recorded when it lands, not before")
	}
	if st.BundleSHA256 != "" {
		t.Fatal("nothing was imported, so no imported bundle digest is known")
	}

	// One this checkout imported at the same revision keeps its digest.
	lock.RecordConnector("bluesky", "prod", project.ConnectorState{Revision: 24, ContentSHA256: "old", BundleSHA256: "imported"})
	if err := adoptUnchanged(conns, lock, "prod", root); err != nil {
		t.Fatal(err)
	}
	if st, _ := lock.ConnectorState("bluesky", "prod"); st.BundleSHA256 != "imported" || st.ContentSHA256 != "c" {
		t.Fatalf("bluesky = %+v", st)
	}
	loaded, err := project.LoadLock(root)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := loaded.ConnectorState("bluesky", "prod"); st.Revision != 24 {
		t.Fatal("the adoption should be saved")
	}
}

func TestDisplayKeepsTheTOMLSpelling(t *testing.T) {
	if got := display("Email & password"); got != `"Email & password"` {
		t.Fatalf("got %s", got)
	}
	if got := display(nil); got != "null" {
		t.Fatalf("got %s", got)
	}
}

// Shared code is found at any depth, a grouping folder's included, but not
// inside a connector, whose own pass already checks it.
func TestSharedDirsFindsSharedCodeAtAnyDepth(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{
		"functions/_shared", "functions/auth/_shared/inner", "functions/auth/bluesky/_private",
		"functions/__pycache__", "functions/auth/__pycache__",
	} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &project.Config{Root: root, Project: project.ProjectSection{FunctionsDir: "functions"}}
	got, err := sharedDirs(cfg, []project.Connector{{Name: "bluesky", Dir: "auth/bluesky"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"functions/_shared", "functions/auth/_shared"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// A connector check that cannot resolve an installed package says to run
// `notte stack sync --force`, so that command has to rebuild the connector
// environment, not only the functions'.
func TestSyncForceRebuildsTheConnectorEnvironment(t *testing.T) {
	if _, err := pyenv.FindToolchain(); err != nil {
		t.Skip("uv not installed")
	}
	server := healthServer(t)

	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "sk-test")
	env.SetEnv("NOTTE_API_URL", server.URL)
	origFormat, origForce := outputFormat, stackSyncForce
	t.Cleanup(func() { outputFormat, stackEnv, stackSyncForce = origFormat, "", origForce })
	outputFormat, stackEnv, stackSyncForce = "text", "", true

	dir := initInto(t)
	unit := filepath.Join(dir, "functions", "bluesky")
	if err := os.MkdirAll(unit, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"login.py", "verifier.py", "connector.toml"} {
		if err := os.WriteFile(filepath.Join(unit, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var forced []string
	origSync := syncEnvironment
	t.Cleanup(func() { syncEnvironment = origSync })
	syncEnvironment = func(_ context.Context, _ *pyenv.Toolchain, req pyenv.SyncRequest) (*pyenv.SyncResult, error) {
		if req.Force {
			forced = append(forced, filepath.Base(req.VenvDir))
		}
		return &pyenv.SyncResult{VenvDir: req.VenvDir, Python: req.Health.PythonVersion}, nil
	}

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var runErr error
	stdout, stderr := testutil.CaptureOutput(func() { runErr = runStackSync(cmd, nil) })
	if runErr != nil {
		t.Fatalf("sync: %v\n%s%s", runErr, stdout, stderr)
	}
	want := []string{"venv", "venv-" + ConnectorSDKGeneration}
	if strings.Join(forced, ",") != strings.Join(want, ",") {
		t.Fatalf("sync --force rebuilt %v, want %v", forced, want)
	}
}

// Checking only a connector in a stack that also has functions skips the
// functions' source pass, so the connector pass must take the shared code
// nothing else looks at: a helper only connectors use, or one no unit imports
// yet. A helper a function bundles stays with the functions' runtime.
func TestConnectorOnlyCheckInAMixedStackChecksSharedCode(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"functions/__init__.py":               "",
		"functions/_shared/__init__.py":       "",
		"functions/_shared/for_functions.py":  "def greet() -> str:\n    return 'hi'\n",
		"functions/_shared/for_connectors.py": "def broken() -> int:\n    return 'not an int'\n",
		"functions/hello/main.py":             "from .._shared.for_functions import greet\n\n\ndef run() -> str:\n    return greet()\n",
		"functions/bluesky/login.py":          "",
		"functions/bluesky/verifier.py":       "",
		"functions/bluesky/connector.toml":    "",
	}
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &project.Config{Root: root, Project: project.ProjectSection{FunctionsDir: "functions"}}
	functions, connectors, err := project.DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(functions) != 1 || len(connectors) != 1 {
		t.Fatalf("fixture should be one function and one connector, got %v %v", functions, connectors)
	}

	dirs, exclude, err := connectorSharedTargets(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dirs, ",") != "functions/_shared" {
		t.Fatalf("a connector-only check must cover the shared directories, got %v", dirs)
	}
	if strings.Join(exclude, ",") != "functions/_shared/for_functions.py" {
		t.Fatalf("only what functions bundle is left to their runtime, got %v", exclude)
	}

	// With a function selected, the functions' pass covers shared code.
	dirs, exclude, err = connectorSharedTargets(cfg, functions)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 0 || len(exclude) != 0 {
		t.Fatalf("the functions' pass already ran, got %v %v", dirs, exclude)
	}
}

// sync builds the editor's environment while a stack is being repaired, so a
// layout error stops only the connector environment, and says why.
func TestSyncSurvivesALayoutError(t *testing.T) {
	if _, err := pyenv.FindToolchain(); err != nil {
		t.Skip("uv not installed")
	}
	server := healthServer(t)
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "sk-test")
	env.SetEnv("NOTTE_API_URL", server.URL)
	origFormat, origForce := outputFormat, stackSyncForce
	t.Cleanup(func() { outputFormat, stackEnv, stackSyncForce = origFormat, "", origForce })
	outputFormat, stackEnv, stackSyncForce = "text", "", false

	dir := initInto(t)
	unit := filepath.Join(dir, "functions", "half")
	if err := os.MkdirAll(unit, 0o755); err != nil {
		t.Fatal(err)
	}
	// login.py without verifier.py is an unfinished connector.
	if err := os.WriteFile(filepath.Join(unit, "login.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var synced []string
	origSync := syncEnvironment
	t.Cleanup(func() { syncEnvironment = origSync })
	syncEnvironment = func(_ context.Context, _ *pyenv.Toolchain, req pyenv.SyncRequest) (*pyenv.SyncResult, error) {
		synced = append(synced, filepath.Base(req.VenvDir))
		return &pyenv.SyncResult{VenvDir: req.VenvDir, Python: req.Health.PythonVersion}, nil
	}

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var runErr error
	stdout, stderr := testutil.CaptureOutput(func() { runErr = runStackSync(cmd, nil) })
	if runErr != nil {
		t.Fatalf("a layout error should not fail sync: %v", runErr)
	}
	if strings.Join(synced, ",") != "venv" {
		t.Fatalf("synced %v, want the functions' environment only", synced)
	}
	if !strings.Contains(stdout+stderr, "connector environment not synced: half") {
		t.Fatalf("the skipped environment should be explained:\n%s%s", stdout, stderr)
	}
}

// healthServer answers /functions/health for any SDK generation with the
// recorded staging report.
func healthServer(t *testing.T) *httptest.Server {
	t.Helper()
	report, err := os.ReadFile(filepath.Join("..", "pyenv", "testdata", "health_ok.json"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/functions/health" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var h map[string]any
		if err := json.Unmarshal(report, &h); err != nil {
			t.Error(err)
		}
		h["sdk_generation"] = r.URL.Query().Get("sdk_generation")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(h)
	}))
	t.Cleanup(server.Close)
	return server
}
