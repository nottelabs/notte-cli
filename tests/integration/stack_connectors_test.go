//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nottelabs/notte-cli/internal/auth"
)

// connectorTestSlug is the one catalog entry this test owns.
//
// Fixed rather than unique per run, because the API cannot delete a template:
// the closest it has is unlinking a template's functions, which leaves the row
// in the catalog. A slug per run would leave one row behind per CI run; a
// fixed one leaves exactly one, and every run updates it.
const connectorTestSlug = "notte-cli-integration-test"

// The shared contract, cut down to what the two roles return. Test data only.
const testContract = `from pydantic import BaseModel


class LoginResult(BaseModel):
    success: bool
    detail: str = ""


class VerifierResult(BaseModel):
    authenticated: bool
    confidence: float = 0.0
    reason: str = ""
`

// The roles never touch a browser. The API only checks them and installs
// them; nothing here runs a login.
const testLogin = `"""notte-cli integration test connector (run %s). Test data; not a real login."""

from .._shared.contract import LoginResult

_RUN = %q


def run(session_id: str) -> LoginResult:
    return LoginResult(success=False, detail=f"test connector {_RUN} for {session_id}")
`

const testVerifier = `"""notte-cli integration test connector (run %s). Test data; not a real verifier."""

from .._shared.contract import VerifierResult


def run(session_id: str) -> VerifierResult:
    return VerifierResult(authenticated=False, reason="test connector, session " + session_id)
`

// catalogAPI calls the managed-auth routes with the connectors org key. The
// CLI has no command for them.
type catalogAPI struct {
	t    *testing.T
	base string
	key  string
}

func (c catalogAPI) do(method, path string) (int, []byte) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}

type adminTemplate struct {
	ID            string `json:"id"`
	Slug          string `json:"slug"`
	Description   string `json:"description"`
	Connectable   bool   `json:"connectable"`
	UseStaticIP   bool   `json:"use_static_ip"`
	LoginFunction *struct {
		ID        string `json:"id"`
		Published bool   `json:"published"`
	} `json:"login_function"`
	VerifierFunction *struct {
		ID        string `json:"id"`
		Published bool   `json:"published"`
	} `json:"verifier_function"`
}

func (c catalogAPI) template(slug string) *adminTemplate {
	c.t.Helper()
	status, body := c.do(http.MethodGet, "/managed-auth/templates/admin")
	if status != http.StatusOK {
		c.t.Fatalf("GET /managed-auth/templates/admin: HTTP %d: %s", status, body)
	}
	var list []adminTemplate
	if err := json.Unmarshal(body, &list); err != nil {
		c.t.Fatal(err)
	}
	for i := range list {
		if list[i].Slug == slug {
			return &list[i]
		}
	}
	return nil
}

// unlink takes the test connector out of service and deletes its two
// functions: everything the API lets a client remove. The template row stays,
// connectable no more, because no route deletes one.
func (c catalogAPI) unlink(slug string) {
	c.t.Helper()
	tmpl := c.template(slug)
	if tmpl == nil {
		return
	}
	if status, body := c.do(http.MethodDelete, "/managed-auth/templates/"+tmpl.ID+"/publish"); status >= 300 {
		c.t.Errorf("unlink %s: HTTP %d: %s", slug, status, body)
		return
	}
	for _, fn := range []*struct {
		ID        string `json:"id"`
		Published bool   `json:"published"`
	}{tmpl.LoginFunction, tmpl.VerifierFunction} {
		if fn == nil {
			continue
		}
		if status, body := c.do(http.MethodDelete, "/functions/"+fn.ID); status >= 300 {
			c.t.Errorf("delete function %s of %s: HTTP %d: %s", fn.ID, slug, status, body)
		}
	}
}

var holdsRevisionRe = regexp.MustCompile(`holds revision (\d+)`)

// Deploys a connector to the environment in NOTTE_API_URL the way a user
// would, through `notte stack check`, `deploy --dry-run`, `deploy` and
// `status`, and checks what the managed-auth API then holds.
//
// Importing a connector is restricted to the Managed Auth Connectors
// organization, so this needs that organization's key for the same
// environment, in NOTTE_CATALOG_API_KEY.
func TestStackDeploysAConnector(t *testing.T) {
	key := os.Getenv("NOTTE_CATALOG_API_KEY")
	if key == "" {
		t.Fatal("NOTTE_CATALOG_API_KEY must hold the Managed Auth Connectors organization's API key for NOTTE_API_URL: " +
			"only that organization can import a connector")
	}
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatal("notte stack needs uv on PATH: https://docs.astral.sh/uv/")
	}
	base := strings.TrimRight(os.Getenv("NOTTE_API_URL"), "/")
	if base == "" {
		t.Fatal("NOTTE_API_URL must name the environment to deploy to")
	}
	env := auth.ResolveEnvLabel(base)
	api := catalogAPI{t: t, base: base, key: key}
	t.Cleanup(func() { api.unlink(connectorTestSlug) })

	run := randomSuffix(t)
	dir := filepath.Join(t.TempDir(), "stack")
	unit := filepath.Join(dir, "functions", "notte_cli_integration_test")
	for _, d := range []string{filepath.Join(dir, "functions", "_shared"), unit} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "notte.toml"), fmt.Sprintf(`[project]
name = "connector-it"

[env.%s]
api_url = %q
api_key = "${env:NOTTE_CATALOG_API_KEY}"
`, env, base))
	writeFile(t, filepath.Join(dir, "functions", "__init__.py"), "")
	writeFile(t, filepath.Join(dir, "functions", "_shared", "__init__.py"), "")
	writeFile(t, filepath.Join(dir, "functions", "_shared", "contract.py"), testContract)
	writeFile(t, filepath.Join(unit, "__init__.py"), "")
	writeFile(t, filepath.Join(unit, "login.py"), fmt.Sprintf(testLogin, run, run))
	writeFile(t, filepath.Join(unit, "verifier.py"), fmt.Sprintf(testVerifier, run))
	description := "Test data from notte-cli's integration tests, run " + run + ". Not a real connector."
	settings := fmt.Sprintf(`# The directory is an importable package name; the catalog slug has dashes.
slug = %q
name = "notte-cli integration test"
domain = "example.com"
category = "Testing"
color = "#123456"
description = %q
proxy_country = "us"
use_static_ip = true
%%s
[login]
name = "notte-cli integration test login"
description = "Test data. Never signs in."

[verifier]
name = "notte-cli integration test verifier"
description = "Test data. Never reports a session as signed in."
`, connectorTestSlug, description)
	writeFile(t, filepath.Join(unit, "connector.toml"), fmt.Sprintf(settings, ""))

	bin := buildNotte(t)

	requireSuccess(t, runStack(t, bin, dir, 10*time.Minute, "stack", "check", "--env", env))

	// A fresh checkout knows no revision. If an earlier run left the test
	// connector installed, its contents differ (the run id is in them), and
	// deploy must refuse to overwrite it. Taking it over deliberately is
	// what revision in connector.toml is for.
	preview := runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", "--env", env, "--dry-run")
	if preview.ExitCode != 0 {
		m := holdsRevisionRe.FindStringSubmatch(preview.Stderr)
		if m == nil {
			t.Fatalf("dry run failed for a reason other than a newer revision:\nstdout: %s\nstderr: %s", preview.Stdout, preview.Stderr)
		}
		if !strings.Contains(preview.Stderr, "set revision = "+m[1]) {
			t.Fatalf("the refusal should say how to take the connector over: %s", preview.Stderr)
		}
		writeFile(t, filepath.Join(unit, "connector.toml"), fmt.Sprintf(settings, "revision = "+m[1]+"\n"))
		preview = runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", "--env", env, "--dry-run")
	}
	requireSuccess(t, preview)
	var dry struct {
		DryRun     bool `json:"dry_run"`
		Connectors []struct {
			Slug             string `json:"slug"`
			Action           string `json:"action"`
			PreviousRevision *int   `json:"previous_revision"`
			Revision         int    `json:"revision"`
			LoginChanged     bool   `json:"login_changed"`
		} `json:"connectors"`
	}
	decodeStack(t, preview, &dry)
	if !dry.DryRun || len(dry.Connectors) != 1 || dry.Connectors[0].Slug != connectorTestSlug {
		t.Fatalf("dry run = %+v", dry)
	}
	planned := dry.Connectors[0]
	if planned.Action == "no_change" || !planned.LoginChanged {
		t.Fatalf("new contents should be an import that changes the login: %+v", planned)
	}
	if planned.PreviousRevision != nil && planned.Revision != *planned.PreviousRevision+1 {
		t.Fatalf("the next revision is one above the installed one: %+v", planned)
	}
	if _, err := os.Stat(filepath.Join(dir, "notte.lock.json")); err == nil {
		t.Fatal("a dry run must not write the lock")
	}

	deployed := runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", "--env", env, "--yes")
	requireSuccess(t, deployed)
	var out struct {
		Connectors []struct {
			Slug     string `json:"slug"`
			Action   string `json:"action"`
			Revision int    `json:"revision"`
		} `json:"connectors"`
	}
	decodeStack(t, deployed, &out)
	if len(out.Connectors) != 1 || out.Connectors[0].Revision != planned.Revision {
		t.Fatalf("deploy = %+v, planned revision %d", out, planned.Revision)
	}

	// What the API now holds: the template with this run's description and
	// both roles installed, published and linked.
	tmpl := api.template(connectorTestSlug)
	if tmpl == nil {
		t.Fatalf("%s is not in the catalog after deploy", connectorTestSlug)
	}
	if tmpl.Description != description || !tmpl.UseStaticIP {
		t.Fatalf("template = %+v", tmpl)
	}
	if !tmpl.Connectable || tmpl.LoginFunction == nil || tmpl.VerifierFunction == nil ||
		!tmpl.LoginFunction.Published || !tmpl.VerifierFunction.Published {
		t.Fatalf("both roles should be installed and published: %+v", tmpl)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "notte.lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Connectors []struct {
			Slug string `json:"slug"`
			Envs map[string]struct {
				Revision int `json:"revision"`
			} `json:"envs"`
		} `json:"connectors"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		t.Fatal(err)
	}
	if len(lock.Connectors) != 1 || lock.Connectors[0].Envs[env].Revision != planned.Revision {
		t.Fatalf("lock = %s", raw)
	}

	status := runStack(t, bin, dir, time.Minute, "stack", "status", "--env", env)
	requireSuccess(t, status)
	var st struct {
		Connectors []struct {
			Slug     string `json:"slug"`
			State    string `json:"state"`
			Revision int    `json:"revision"`
		} `json:"connectors"`
	}
	decodeStack(t, status, &st)
	if len(st.Connectors) != 1 || st.Connectors[0].State != "up to date" || st.Connectors[0].Revision != planned.Revision {
		t.Fatalf("status = %+v", st)
	}

	// The same contents again write nothing.
	again := runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", "--env", env, "--yes")
	requireSuccess(t, again)
	var second struct {
		Connectors []struct {
			Action string `json:"action"`
		} `json:"connectors"`
	}
	decodeStack(t, again, &second)
	if len(second.Connectors) != 1 || second.Connectors[0].Action != "no_change" {
		t.Fatalf("a second deploy should change nothing: %s", again.Stdout)
	}
}

// A connector check that cannot resolve an installed package tells people to
// run `notte stack sync --force`. That has to rebuild the connector
// environment (.notte/venv-v110), not only the functions' one. Sync only reads
// the runtimes' reports, so any account's key will do.
func TestStackSyncForceRebuildsTheConnectorEnvironment(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatal("notte stack needs uv on PATH: https://docs.astral.sh/uv/")
	}
	dir := filepath.Join(t.TempDir(), "stack")
	bin := buildNotte(t)
	requireSuccess(t, runStack(t, bin, filepath.Dir(dir), time.Minute, "stack", "init", dir, "--name", "sync-it"))

	writeLocalConnector(t, dir, "sync_it")

	var synced struct {
		ConnectorVenv string `json:"connector_venv"`
	}
	result := runStack(t, bin, dir, 5*time.Minute, "stack", "sync")
	requireSuccess(t, result)
	decodeStack(t, result, &synced)
	if filepath.Base(synced.ConnectorVenv) != "venv-v110" {
		t.Fatalf("sync should build the connector environment too: %s", result.Stdout)
	}
	venv := filepath.Join(dir, ".notte", "venv-v110")
	marker := filepath.Join(venv, "left-by-a-broken-build")
	writeFile(t, marker, "")

	requireSuccess(t, runStack(t, bin, dir, 5*time.Minute, "stack", "sync"))
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("a plain sync should reuse a connector environment whose stamp matches")
	}

	requireSuccess(t, runStack(t, bin, dir, 5*time.Minute, "stack", "sync", "--force"))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("sync --force left the connector environment as it was (stat: %v)", err)
	}
	if _, err := os.Stat(filepath.Join(venv, "pyvenv.cfg")); err != nil {
		t.Fatalf("sync --force left no connector environment: %v", err)
	}
}

// writeLocalConnector adds a connector that is only ever checked or synced,
// never deployed, to a stack made by `notte stack init`. Test data only.
func writeLocalConnector(t *testing.T, dir, name string) string {
	t.Helper()
	unit := filepath.Join(dir, "functions", name)
	if err := os.MkdirAll(unit, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "functions", "_shared", "contract.py"), testContract)
	writeFile(t, filepath.Join(unit, "__init__.py"), "")
	writeFile(t, filepath.Join(unit, "login.py"), fmt.Sprintf(testLogin, name, name))
	writeFile(t, filepath.Join(unit, "verifier.py"), fmt.Sprintf(testVerifier, name))
	writeFile(t, filepath.Join(unit, "connector.toml"), fmt.Sprintf(`slug = %q
name = "notte-cli local test"
domain = "example.com"
category = "Testing"
color = "#123456"
description = "Test data. Never deployed."
proxy_country = "us"

[login]
name = "local test login"
description = "Test data."

[verifier]
name = "local test verifier"
description = "Test data."
`, strings.ReplaceAll(name, "_", "-")))
	return unit
}

// Checking only a connector in a stack that also has functions: a broken
// shared helper nothing imports yet is still checked, and a run() that takes
// session_id as anything but a string is refused, which the API would accept.
// Check only reads the runtimes' reports, so any account's key will do.
func TestStackCheckOfAConnectorInAMixedStack(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatal("notte stack needs uv on PATH: https://docs.astral.sh/uv/")
	}
	dir := filepath.Join(t.TempDir(), "stack")
	bin := buildNotte(t)
	requireSuccess(t, runStack(t, bin, filepath.Dir(dir), time.Minute, "stack", "init", dir, "--name", "check-it"))
	unit := writeLocalConnector(t, dir, "check_it")
	login := filepath.Join(unit, "login.py")
	good, err := os.ReadFile(login)
	if err != nil {
		t.Fatal(err)
	}
	requireSuccess(t, runStack(t, bin, dir, 10*time.Minute, "stack", "check", "check_it"))

	helper := filepath.Join(dir, "functions", "_shared", "unused_helper.py")
	writeFile(t, helper, "def broken() -> int:\n    return \"not an int\"\n")
	result := runStack(t, bin, dir, 5*time.Minute, "stack", "check", "check_it")
	if result.ExitCode == 0 || !strings.Contains(result.Stdout+result.Stderr, "unused_helper.py") {
		t.Fatalf("a broken shared helper should fail the check:\nstdout: %s\nstderr: %s", result.Stdout, result.Stderr)
	}
	if err := os.Remove(helper); err != nil {
		t.Fatal(err)
	}

	writeFile(t, login, strings.Replace(string(good), "session_id: str)", "session_id: int)", 1))
	result = runStack(t, bin, dir, 5*time.Minute, "stack", "check", "check_it")
	if result.ExitCode == 0 || !strings.Contains(result.Stdout+result.Stderr, "annotates session_id as int") {
		t.Fatalf("run(session_id: int) should fail the check:\nstdout: %s\nstderr: %s", result.Stdout, result.Stderr)
	}
}
