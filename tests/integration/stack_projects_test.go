//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A folder with project.toml is a function project. Runs the real commands:
// check accepts the same function name in a project and outside it, status
// reports the project, and deploy refuses the project's function before
// uploading anything, because the API cannot put a function in a project yet.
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
	projectDir := filepath.Join(dir, "functions", "scrapers")
	if err := os.MkdirAll(filepath.Join(projectDir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(projectDir, "project.toml"), "name = \"Stack IT scrapers\"\n")
	writeFile(t, filepath.Join(projectDir, name, "main.py"), string(main))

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

	var status struct {
		Functions []struct {
			Name    string `json:"name"`
			Project string `json:"project"`
			State   string `json:"state"`
		} `json:"functions"`
	}
	result = runStack(t, bin, dir, 2*time.Minute, "stack", "status")
	requireSuccess(t, result)
	decodeStack(t, result, &status)
	var found bool
	for _, f := range status.Functions {
		if f.Name == "scrapers/"+name {
			found = f.Project == "Stack IT scrapers" && f.State == "not deployed"
		}
	}
	if !found {
		t.Fatalf("status should report the project: %s", result.Stdout)
	}

	// deploy refuses, and uploads nothing: no lockfile is written.
	result = runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", "scrapers/"+name, "--yes")
	requireFailure(t, result)
	for _, want := range []string{"function project", "nothing was uploaded", "/functions/projects"} {
		if !strings.Contains(result.Stderr, want) {
			t.Errorf("deploy error should mention %q:\n%s", want, result.Stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "notte.lock.json")); err == nil {
		raw, _ := os.ReadFile(filepath.Join(dir, "notte.lock.json"))
		var lock stackLock
		_ = json.Unmarshal(raw, &lock)
		if len(lock.Functions) > 0 {
			t.Fatalf("deploy recorded functions it should have refused: %s", raw)
		}
	}

	// The function outside the project deploys as before.
	var doctor struct {
		Env string `json:"env"`
	}
	result = runStack(t, bin, dir, 2*time.Minute, "stack", "doctor")
	requireSuccess(t, result)
	decodeStack(t, result, &doctor)
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(dir, "notte.lock.json")); err == nil {
			cleanupFunction(t, lockedID(readStackLock(t, dir), name+"/main.py", doctor.Env))
		}
	})
	// By path: the bare name also selects the project's namesake.
	requireSuccess(t, runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", "functions/"+name, "--yes"))
	deployedID := lockedID(readStackLock(t, dir), name+"/main.py", doctor.Env)
	if deployedID == "" {
		t.Fatalf("deploy %s recorded no id", name)
	}

	// pull into a checkout whose only namesake is inside a project. The
	// listing says nothing about projects, so the remote function must not be
	// attached to the project's function: it lands as <name>.py.
	other := filepath.Join(t.TempDir(), "other")
	requireSuccess(t, runStack(t, bin, filepath.Dir(other), time.Minute, "stack", "init", other, "--name", "stack-it"))
	otherProject := filepath.Join(other, "functions", "scrapers")
	if err := os.MkdirAll(filepath.Join(otherProject, name), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(otherProject, "project.toml"), "name = \"Stack IT scrapers\"\n")
	writeFile(t, filepath.Join(otherProject, name, "main.py"), string(main))
	requireSuccess(t, runStack(t, bin, other, 5*time.Minute, "stack", "pull", "--write-sources=false"))
	lock := readStackLock(t, other)
	if got := lockedID(lock, "scrapers/"+name+"/main.py", doctor.Env); got != "" {
		t.Fatalf("pull attached the remote %s to the project's function", name)
	}
	if got := lockedID(lock, name+".py", doctor.Env); got != deployedID {
		t.Fatalf("pull should record the remote %s as %s.py, got id %q", name, name, got)
	}

}
