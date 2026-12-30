//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nottelabs/notte-cli/internal/auth"
)

// buildNotte builds the CLI into a test-owned directory. The notte stack
// commands run from inside a stack, so they need a binary rather than
// `go run ./cmd/notte` from the repository root.
func buildNotte(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "notte")
	root, err := filepath.Abs(getProjectRoot())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/notte")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// runStack runs `notte -o json <args>` with dir as the working directory.
func runStack(t *testing.T, bin, dir string, timeout time.Duration, args ...string) CLIResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, append([]string{"-o", "json"}, args...)...)
	cmd.Dir = dir
	cmd.Env = os.Environ()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	exitCode := 0
	if err := cmd.Run(); err != nil {
		exitCode = -1
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		}
	}
	return CLIResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: exitCode}
}

func decodeStack(t *testing.T, result CLIResult, out any) {
	t.Helper()
	if err := json.Unmarshal([]byte(result.Stdout), out); err != nil {
		t.Fatalf("invalid JSON: %v\nstdout: %s\nstderr: %s", err, result.Stdout, result.Stderr)
	}
}

func randomSuffix(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type stackLock struct {
	Functions []struct {
		Path string `json:"path"`
		Envs map[string]struct {
			FunctionID string `json:"function_id"`
			Version    string `json:"version"`
			Project    string `json:"project"`
		} `json:"envs"`
	} `json:"functions"`
}

func readStackLock(t *testing.T, dir string) stackLock {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "notte.lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lock stackLock
	if err := json.Unmarshal(raw, &lock); err != nil {
		t.Fatal(err)
	}
	return lock
}

func lockedID(lock stackLock, path, env string) string {
	for _, f := range lock.Functions {
		if f.Path == path {
			return f.Envs[env].FunctionID
		}
	}
	return ""
}

// deleteFunctionSecret removes a function_env secret by name. The CLI has no
// command for it, so this calls the API directly, at the endpoint the stack
// commands reported using.
func deleteFunctionSecret(t *testing.T, base, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	base = strings.TrimRight(base, "/")
	// The credential the CLI used: NOTTE_API_KEY_FILE wins over NOTTE_API_KEY.
	key, _, err := auth.GetAPIKey("")
	if err != nil {
		t.Logf("Warning: no credential to delete secret %s: %v", name, err)
		return
	}
	do := func(method, url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		return http.DefaultClient.Do(req)
	}
	resp, err := do(http.MethodGet, base+"/secrets?namespace=function_env")
	if err != nil {
		t.Logf("Warning: list secrets: %v", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	var list struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Logf("Warning: list secrets: %v", err)
		return
	}
	for _, s := range list.Items {
		if s.Name != name {
			continue
		}
		del, err := do(http.MethodDelete, base+"/secrets/"+s.ID)
		if err != nil {
			t.Logf("Warning: delete secret %s: %v", name, err)
			continue
		}
		_ = del.Body.Close()
		if del.StatusCode >= 300 {
			t.Logf("Warning: delete secret %s: HTTP %d", name, del.StatusCode)
		}
	}
}

// Runs every `notte stack` command the way a user would, against the real API:
// scaffold a stack, add functions, build the environment, check, deploy,
// report status, compare and push secrets, and adopt the deployed function
// from a second checkout.
func TestStackScaffoldDeployAndAdopt(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatal("notte stack needs uv on PATH: https://docs.astral.sh/uv/")
	}
	suffix := randomSuffix(t)
	fnName := "stack_it_" + suffix
	secretFn := fnName + "_secret"
	secretName := "STACK_IT_" + strings.ToUpper(suffix)
	description := "stack integration test " + suffix

	dir := filepath.Join(t.TempDir(), "stack")
	bin := buildNotte(t)

	// init
	requireSuccess(t, runStack(t, bin, filepath.Dir(dir), time.Minute, "stack", "init", dir, "--name", "stack-it"))
	for _, rel := range []string{"notte.toml", "functions/hello/main.py", "functions/hello/function.toml"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Fatalf("init did not write %s", rel)
		}
	}

	// new, with a setting in the file new writes beside the function
	var created struct {
		Settings string `json:"settings"`
	}
	result := runStack(t, bin, dir, time.Minute, "stack", "new", fnName)
	requireSuccess(t, result)
	decodeStack(t, result, &created)
	settingsPath := filepath.Join(dir, created.Settings)
	settings, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("new did not write its settings file: %v", err)
	}
	writeFile(t, settingsPath, string(settings)+fmt.Sprintf("\ndescription = %q\n", description))

	// A second function reads a secret, so secrets diff has something to report.
	requireSuccess(t, runStack(t, bin, dir, time.Minute, "stack", "new", secretFn))
	writeFile(t, filepath.Join(dir, "functions", secretFn, "main.py"), fmt.Sprintf(`from notte_sdk.types import os
from pydantic import BaseModel


class Response(BaseModel):
    configured: bool


def run() -> Response:
    return Response(configured=bool(os.environ["%s"]))
`, secretName))

	// sync
	var synced struct {
		Python    string   `json:"python"`
		Installed []string `json:"installed"`
	}
	result = runStack(t, bin, dir, 5*time.Minute, "stack", "sync")
	requireSuccess(t, result)
	decodeStack(t, result, &synced)
	if synced.Python == "" || len(synced.Installed) == 0 {
		t.Fatalf("sync built no environment: %s", result.Stdout)
	}

	// check
	var checked struct {
		Failed    int `json:"failed"`
		Functions []struct {
			Name string `json:"name"`
		} `json:"functions"`
	}
	result = runStack(t, bin, dir, 5*time.Minute, "stack", "check")
	requireSuccess(t, result)
	decodeStack(t, result, &checked)
	if checked.Failed != 0 || len(checked.Functions) != 3 {
		t.Fatalf("check: %s", result.Stdout)
	}

	// doctor
	var doctor struct {
		Env           string `json:"env"`
		APIURL        string `json:"api_url"`
		RuntimeStatus string `json:"runtime_status"`
	}
	result = runStack(t, bin, dir, 2*time.Minute, "stack", "doctor")
	requireSuccess(t, result)
	decodeStack(t, result, &doctor)
	if doctor.Env == "" || doctor.APIURL == "" || doctor.RuntimeStatus == "" {
		t.Fatalf("doctor: %s", result.Stdout)
	}
	env := doctor.Env

	// deploy. Cleanup reads the lockfile when the test ends, so whatever was
	// created is deleted even if a later step fails.
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(dir, "notte.lock.json")); err != nil {
			return // nothing was deployed
		}
		lock := readStackLock(t, dir)
		for _, path := range []string{fnName + "/main.py", secretFn + "/main.py"} {
			cleanupFunction(t, lockedID(lock, path, env))
		}
	})
	for _, name := range []string{fnName, secretFn} {
		requireSuccess(t, runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", name, "--yes"))
	}
	lock := readStackLock(t, dir)
	fnID := lockedID(lock, fnName+"/main.py", env)
	secretFnID := lockedID(lock, secretFn+"/main.py", env)
	if fnID == "" || secretFnID == "" {
		t.Fatalf("deploy recorded no function id under %q in notte.lock.json", env)
	}

	// The description from the settings file reached the deployed function.
	result = runCLI(t, "functions", "show", "--function-id", fnID)
	requireSuccess(t, result)
	var shown struct {
		Description string `json:"description"`
	}
	decodeStack(t, result, &shown)
	if shown.Description != description {
		t.Fatalf("deployed description = %q, want %q from function.toml", shown.Description, description)
	}

	// status
	var status struct {
		Env       string `json:"env"`
		Functions []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"functions"`
	}
	result = runStack(t, bin, dir, 2*time.Minute, "stack", "status")
	requireSuccess(t, result)
	decodeStack(t, result, &status)
	states := map[string]string{}
	for _, f := range status.Functions {
		states[f.Name] = f.State
	}
	if status.Env != env || states[fnName] != "up to date" || states["hello"] != "not deployed" {
		t.Fatalf("status: %s", result.Stdout)
	}

	// A second deploy of unchanged sources uploads nothing.
	var again struct {
		Unchanged []string `json:"unchanged"`
	}
	result = runStack(t, bin, dir, 5*time.Minute, "stack", "deploy", fnName, "--yes")
	requireSuccess(t, result)
	decodeStack(t, result, &again)
	if !slices.Contains(again.Unchanged, fnName) {
		t.Fatalf("redeploy: %s", result.Stdout)
	}

	// A function in the same account that is not in the stack, requiring a
	// secret nobody sets. On a shared account that is someone else's, and diff
	// must not count it.
	otherSecret := "STACK_IT_OTHER_" + strings.ToUpper(suffix)
	otherFile := filepath.Join(t.TempDir(), "other.py")
	writeFile(t, otherFile, fmt.Sprintf(`from notte_sdk.types import os


def run() -> bool:
    return bool(os.environ["%s"])
`, otherSecret))
	result = runCLI(t, "functions", "create", "--file", otherFile, "--name", fnName+"_unrelated")
	requireSuccess(t, result)
	var unrelated struct {
		FunctionID      string   `json:"function_id"`
		RequiredSecrets []string `json:"required_secrets"`
	}
	decodeStack(t, result, &unrelated)
	t.Cleanup(func() { cleanupFunction(t, unrelated.FunctionID) })
	if !slices.Contains(unrelated.RequiredSecrets, otherSecret) {
		t.Fatalf("the unrelated function should require %s: %s", otherSecret, result.Stdout)
	}

	// secrets diff, then push, then diff again
	var diff struct {
		Missing   []string `json:"missing"`
		Satisfied []string `json:"satisfied"`
	}
	result = runStack(t, bin, dir, 2*time.Minute, "stack", "secrets", "diff")
	requireSuccess(t, result)
	decodeStack(t, result, &diff)
	if !slices.Contains(diff.Missing, secretName) {
		t.Fatalf("secrets diff should report %s as missing: %s", secretName, result.Stdout)
	}
	if slices.Contains(diff.Missing, otherSecret) {
		t.Fatalf("secrets diff counted a function outside the stack: %s", result.Stdout)
	}

	envFile := filepath.Join(t.TempDir(), "secrets.env")
	writeFile(t, envFile, secretName+"=integration-test-value\n")
	t.Cleanup(func() { deleteFunctionSecret(t, doctor.APIURL, secretName) })
	var pushed struct {
		Created []string `json:"created"`
	}
	result = runStack(t, bin, dir, 2*time.Minute, "stack", "secrets", "push", envFile)
	requireSuccess(t, result)
	decodeStack(t, result, &pushed)
	if !slices.Contains(pushed.Created, secretName) {
		t.Fatalf("secrets push: %s", result.Stdout)
	}
	result = runStack(t, bin, dir, 2*time.Minute, "stack", "secrets", "diff")
	requireSuccess(t, result)
	diff.Missing, diff.Satisfied = nil, nil
	decodeStack(t, result, &diff)
	if !slices.Contains(diff.Satisfied, secretName) || slices.Contains(diff.Missing, secretName) {
		t.Fatalf("secrets diff after push: %s", result.Stdout)
	}
	// Every secret the stack needs is set, so diff passes as a user runs it,
	// in text mode, where a missing secret is a non-zero exit.
	result = runStack(t, bin, dir, 2*time.Minute, "-o", "text", "stack", "secrets", "diff")
	requireSuccess(t, result)
	if strings.Contains(result.Stdout+result.Stderr, otherSecret) {
		t.Fatalf("secrets diff reported a function outside the stack:\n%s%s", result.Stdout, result.Stderr)
	}

	// pull: a second checkout adopts the deployed function under the same id.
	other := filepath.Join(t.TempDir(), "other")
	requireSuccess(t, runStack(t, bin, filepath.Dir(other), time.Minute, "stack", "init", other, "--name", "stack-it"))
	result = runStack(t, bin, other, 5*time.Minute, "stack", "pull", "--write-sources=false")
	requireSuccess(t, result)
	var adoptedID string
	for _, f := range readStackLock(t, other).Functions {
		if id := f.Envs[env].FunctionID; id == fnID {
			adoptedID = id
		}
	}
	if adoptedID == "" {
		t.Fatalf("pull did not adopt %s (%s) into the second checkout's lockfile", fnName, fnID)
	}
}
