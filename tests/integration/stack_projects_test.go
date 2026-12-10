//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Project names are fixed rather than random: the API creates a project the
// first time a function names it, and has no route to delete one, so a random
// name would leave a new project in the workspace on every run.
const (
	stackProjectA = "CLI integration stack A"
	stackProjectB = "CLI integration stack B"
)

// A folder with project.toml is a function project. Runs the real commands
// against the API: check accepts the same function name in a project and
// outside it and refuses a settings file that sets a project; deploy creates
// the function in its folder's project; moving the folder to another project
// updates the same function and moves it; renaming the project moves it
// without an upload; pull adopts by id and into the one project function of a
// name.
//
// No API response says which project a function is in, so the test cannot read
// the placement back. A recording proxy in front of the real API checks the
// next best thing: the project the CLI sent on each write, and that the API
// accepted it.
func TestStackFunctionProjects(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatal("notte stack needs uv on PATH: https://docs.astral.sh/uv/")
	}
	bin := buildNotte(t)
	name := "stack_it_" + randomSuffix(t)
	dir := filepath.Join(t.TempDir(), "stack")
	requireSuccess(t, runStack(t, bin, filepath.Dir(dir), time.Minute, "stack", "init", dir, "--name", "stack-it"))

	// The same function in a project and outside it.
	requireSuccess(t, runStack(t, bin, dir, time.Minute, "stack", "new", name))
	main, err := os.ReadFile(filepath.Join(dir, "functions", name, "main.py"))
	if err != nil {
		t.Fatal(err)
	}
	scrapers := filepath.Join(dir, "functions", "scrapers")
	if err := os.MkdirAll(filepath.Join(scrapers, name), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(scrapers, "project.toml"), "name = \"  "+stackProjectA+" \"\n")
	writeFile(t, filepath.Join(scrapers, name, "main.py"), string(main))

	var checked struct {
		Failed    int `json:"failed"`
		Functions []struct {
			Name string `json:"name"`
		} `json:"functions"`
	}
	result := runStack(t, bin, dir, 5*time.Minute, "stack", "check")
	requireSuccess(t, result)
	decodeStack(t, result, &checked)
	ids := map[string]bool{}
	for _, f := range checked.Functions {
		ids[f.Name] = true
	}
	if checked.Failed != 0 || !ids[name] || !ids["scrapers/"+name] {
		t.Fatalf("check should accept %s in a project and outside it: %s", name, result.Stdout)
	}

	// A qualified target selects the project's function only.
	result = runStack(t, bin, dir, 5*time.Minute, "stack", "check", "scrapers/"+name)
	requireSuccess(t, result)
	checked.Functions = nil
	decodeStack(t, result, &checked)
	if len(checked.Functions) != 1 || checked.Functions[0].Name != "scrapers/"+name {
		t.Fatalf("check scrapers/%s should select exactly that function: %s", name, result.Stdout)
	}

	// The folder decides the project: a settings file that sets one is refused.
	settings := filepath.Join(scrapers, name, "function.toml")
	writeFile(t, settings, "project = \"Elsewhere\"\n")
	result = runStack(t, bin, dir, 5*time.Minute, "stack", "check", "scrapers/"+name)
	requireFailure(t, result)
	if want := "functions/scrapers/" + name + "/function.toml sets project"; !strings.Contains(result.Stderr, want) {
		t.Fatalf("check should name the settings file that sets project (%q):\n%s", want, result.Stderr)
	}
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}

	// A project name the API would refuse is caught before any upload.
	writeFile(t, filepath.Join(scrapers, "project.toml"), "name = \""+strings.Repeat("😀", 41)+"\"\n")
	result = runStack(t, bin, dir, 5*time.Minute, "stack", "check", "scrapers/"+name)
	requireFailure(t, result)
	if !strings.Contains(result.Stderr, "at most 80") {
		t.Fatalf("check should refuse an 82-unit project name:\n%s", result.Stderr)
	}
	writeFile(t, filepath.Join(scrapers, "project.toml"), "name = \"  "+stackProjectA+" \"\n")

	status := stackStatus(t, bin, dir)
	if f := status["scrapers/"+name]; f.Project != stackProjectA || f.State != "not deployed" {
		t.Fatalf("status should report the normalized project: %+v", f)
	}

	// Every write from here goes through the recording proxy.
	proxy := startRecordingProxy(t)
	t.Setenv("NOTTE_API_URL", proxy.URL)
	var doctor struct {
		Env string `json:"env"`
	}
	result = runStack(t, bin, dir, 2*time.Minute, "stack", "doctor")
	requireSuccess(t, result)
	decodeStack(t, result, &doctor)
	env := doctor.Env
	created := map[string]bool{}
	t.Cleanup(func() {
		// Projects stay: the API cannot delete one, which is why their names
		// are fixed.
		for id := range created {
			cleanupFunction(t, id)
		}
	})

	// Create, in the folder's project.
	deployed := stackDeploy(t, bin, dir, "scrapers/"+name)
	id := lockedID(readStackLock(t, dir), "scrapers/"+name+"/main.py", env)
	if id == "" {
		t.Fatalf("deploy recorded no id for scrapers/%s", name)
	}
	created[id] = true
	if d := deployed["scrapers/"+name]; d.Action != "created" || d.Project != stackProjectA {
		t.Fatalf("deploy should create scrapers/%s in %q: %+v", name, stackProjectA, d)
	}
	proxy.requireWrite(t, http.MethodPost, "/functions", stackProjectA)
	if got := lockedProject(readStackLock(t, dir), "scrapers/"+name+"/main.py", env); got != stackProjectA {
		t.Fatalf("the lock should record project %q, got %q", stackProjectA, got)
	}

	// Nothing changed: nothing is written, and the project is not resent.
	proxy.reset()
	if d := stackDeploy(t, bin, dir, "scrapers/"+name); len(d) != 0 {
		t.Fatalf("a second deploy should write nothing: %+v", d)
	}
	proxy.requireNoWrites(t)

	// pull knows the project's function by its id. It must not attach it to
	// the namesake outside the project, nor record it at a second path. The
	// workspace may hold other functions, which pull adopts as usual.
	requireSuccess(t, runStack(t, bin, dir, 5*time.Minute, "stack", "pull", "--write-sources=false"))
	if paths := lockedPaths(readStackLock(t, dir), id, env); len(paths) != 1 || paths[0] != "scrapers/"+name+"/main.py" {
		t.Fatalf("pull should leave %s at scrapers/%s only, the lock has it at %v", id, name, paths)
	}

	// Move the function to another project's folder: the same function is
	// updated, not created a second time, and moved into the new project.
	jobs := filepath.Join(dir, "functions", "jobs")
	if err := os.MkdirAll(jobs, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(jobs, "project.toml"), "name = \""+stackProjectB+"\"\n")
	if err := os.Rename(filepath.Join(scrapers, name), filepath.Join(jobs, name)); err != nil {
		t.Fatal(err)
	}
	proxy.reset()
	deployed = stackDeploy(t, bin, dir, "jobs/"+name)
	if d := deployed["jobs/"+name]; d.Action != "updated" || d.FunctionID != id ||
		d.MovedFrom != "scrapers/"+name+"/main.py" || d.Project != stackProjectB {
		t.Fatalf("deploy should update %s from scrapers/%s and move it into %q: %+v", id, name, stackProjectB, d)
	}
	proxy.requireWrite(t, http.MethodPatch, "/functions/"+id, stackProjectB)
	proxy.requireNoWrite(t, http.MethodPost, "/functions")
	lock := readStackLock(t, dir)
	if got := lockedID(lock, "scrapers/"+name+"/main.py", env); got != "" {
		t.Fatalf("the old path should be gone from the lock, still has %s", got)
	}
	if got := lockedProject(lock, "jobs/"+name+"/main.py", env); got != stackProjectB {
		t.Fatalf("the lock should record project %q at the new path, got %q", stackProjectB, got)
	}

	// Rename the project in project.toml: the code is unchanged, so only the
	// project is sent. The emptied scrapers/ folder goes first, since two
	// folders cannot name one project.
	if err := os.RemoveAll(scrapers); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(jobs, "project.toml"), "name = \""+stackProjectA+"\"\n")
	if f := stackStatus(t, bin, dir)["jobs/"+name]; f.State != "project changed" || !strings.Contains(f.Move, stackProjectA) {
		t.Fatalf("status should say the project changes: %+v", f)
	}
	proxy.reset()
	deployed = stackDeploy(t, bin, dir, "jobs/"+name)
	if d := deployed["jobs/"+name]; d.Action != "moved" || d.Project != stackProjectA {
		t.Fatalf("deploy should only move jobs/%s into %q: %+v", name, stackProjectA, d)
	}
	proxy.requireWrite(t, http.MethodPatch, "/functions/"+id, stackProjectA)
	proxy.requireNoWrite(t, http.MethodPost, "/functions/"+id)

	// pull into a checkout whose only namesake is in a project: it is the one
	// local function of that name, so the remote one is adopted into it, and
	// the next deploy would put it in the folder's project.
	other := filepath.Join(t.TempDir(), "other")
	requireSuccess(t, runStack(t, bin, filepath.Dir(other), time.Minute, "stack", "init", other, "--name", "stack-it"))
	otherProject := filepath.Join(other, "functions", "reports")
	if err := os.MkdirAll(filepath.Join(otherProject, name), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(otherProject, "project.toml"), "name = \""+stackProjectB+"\"\n")
	writeFile(t, filepath.Join(otherProject, name, "main.py"), string(main))
	requireSuccess(t, runStack(t, bin, other, 5*time.Minute, "stack", "pull", "--write-sources=false"))
	if got := lockedID(readStackLock(t, other), "reports/"+name+"/main.py", env); got != id {
		t.Fatalf("pull should adopt %s into reports/%s, got %q", id, name, got)
	}
	if f := stackStatus(t, bin, other)["reports/"+name]; !strings.Contains(f.Move, stackProjectB) {
		t.Fatalf("status should say the next deploy moves it into %q: %+v", stackProjectB, f)
	}
}

type stackStatusRow struct {
	Project string `json:"project"`
	Move    string `json:"move"`
	State   string `json:"state"`
}

func stackStatus(t *testing.T, bin, dir string) map[string]stackStatusRow {
	t.Helper()
	var status struct {
		Functions []struct {
			Name string `json:"name"`
			stackStatusRow
		} `json:"functions"`
	}
	result := runStack(t, bin, dir, 2*time.Minute, "stack", "status")
	requireSuccess(t, result)
	decodeStack(t, result, &status)
	out := map[string]stackStatusRow{}
	for _, f := range status.Functions {
		out[f.Name] = f.stackStatusRow
	}
	return out
}

type stackDeployed struct {
	FunctionID string `json:"function_id"`
	Action     string `json:"action"`
	Project    string `json:"project"`
	MovedFrom  string `json:"moved_from"`
}

// stackDeploy deploys target and returns what it wrote, by function.
func stackDeploy(t *testing.T, bin, dir, target string) map[string]stackDeployed {
	t.Helper()
	var out struct {
		Deployed []struct {
			Name string `json:"name"`
			stackDeployed
		} `json:"deployed"`
	}
	result := runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", target, "--yes")
	requireSuccess(t, result)
	decodeStack(t, result, &out)
	deployed := map[string]stackDeployed{}
	for _, d := range out.Deployed {
		deployed[d.Name] = d.stackDeployed
	}
	return deployed
}

func lockedPaths(lock stackLock, id, env string) []string {
	var paths []string
	for _, f := range lock.Functions {
		if st, ok := f.Envs[env]; ok && st.FunctionID == id {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

func lockedProject(lock stackLock, path, env string) string {
	for _, f := range lock.Functions {
		if f.Path == path {
			return f.Envs[env].Project
		}
	}
	return ""
}

// recordedWrite is one request that writes a function, with the project it
// carried: nil when it sent none.
type recordedWrite struct {
	method, path string
	project      *string
	status       int
}

type recordingProxy struct {
	URL   string
	mu    sync.Mutex
	calls []recordedWrite
}

// startRecordingProxy forwards to the real API and records every function
// write: POST /functions, POST /functions/{id} and PATCH /functions/{id}.
func startRecordingProxy(t *testing.T) *recordingProxy {
	t.Helper()
	upstream, err := url.Parse(strings.TrimRight(os.Getenv("NOTTE_API_URL"), "/"))
	if err != nil || upstream.Host == "" {
		t.Fatalf("NOTTE_API_URL must name the API to proxy: %q", os.Getenv("NOTTE_API_URL"))
	}
	rp := &recordingProxy{}
	forward := httputil.NewSingleHostReverseProxy(upstream)
	base := forward.Director
	forward.Director = func(r *http.Request) {
		base(r)
		r.Host = upstream.Host
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write := strings.HasPrefix(r.URL.Path, "/functions") &&
			(r.Method == http.MethodPost || r.Method == http.MethodPatch) &&
			strings.Count(strings.Trim(r.URL.Path, "/"), "/") <= 1
		if !write {
			forward.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		forward.ServeHTTP(sw, r)
		rp.mu.Lock()
		rp.calls = append(rp.calls, recordedWrite{
			method: r.Method, path: r.URL.Path, project: sentProject(r.Header.Get("Content-Type"), body), status: sw.status,
		})
		rp.mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	rp.URL = srv.URL
	return rp
}

// sentProject reads the project field from a multipart form or a JSON body.
func sentProject(contentType string, body []byte) *string {
	mediaType, params, _ := mime.ParseMediaType(contentType)
	if mediaType == "multipart/form-data" {
		form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(32 << 20)
		if err != nil {
			return nil
		}
		if v, ok := form.Value["project"]; ok && len(v) > 0 {
			return &v[0]
		}
		return nil
	}
	var fields map[string]any
	if json.Unmarshal(body, &fields) != nil {
		return nil
	}
	if v, ok := fields["project"].(string); ok {
		return &v
	}
	return nil
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (p *recordingProxy) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = nil
}

// requireWrite checks that a write to path sent project and that the API
// accepted it.
func (p *recordingProxy) requireWrite(t *testing.T, method, path, project string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.calls {
		if c.method == method && c.path == path && c.project != nil && *c.project == project {
			if c.status/100 != 2 {
				t.Fatalf("%s %s with project %q answered %d", method, path, project, c.status)
			}
			return
		}
	}
	t.Fatalf("no %s %s sent project %q; writes: %s", method, path, project, p.describe())
}

func (p *recordingProxy) requireNoWrite(t *testing.T, method, path string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.calls {
		if c.method == method && c.path == path {
			t.Fatalf("unexpected %s %s; writes: %s", method, path, p.describe())
		}
	}
}

func (p *recordingProxy) requireNoWrites(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) > 0 {
		t.Fatalf("expected no writes: %s", p.describe())
	}
}

func (p *recordingProxy) describe() string {
	var parts []string
	for _, c := range p.calls {
		project := "<none>"
		if c.project != nil {
			project = *c.project
		}
		parts = append(parts, c.method+" "+c.path+" project="+project)
	}
	return strings.Join(parts, "; ")
}
