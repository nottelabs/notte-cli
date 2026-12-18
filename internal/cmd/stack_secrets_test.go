package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/auth"
	"github.com/nottelabs/notte-cli/internal/project"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

// secretsDiffAccount serves an account holding this stack's function and
// someone else's. Each requires one secret; only ours is configured.
func secretsDiffAccount(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/functions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"page": 1, "page_size": 100, "has_next": false,
				"items": []map[string]any{
					{
						"function_id": "fn_ours", "name": "hello", "latest_version": "v1",
						"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
						"required_secrets": []string{"OURS_KEY"},
					},
					{
						"function_id": "fn_theirs", "name": "someone_elses", "latest_version": "v1",
						"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
						"required_secrets": []string{"THEIRS_KEY"},
					},
				},
			})
		case "/secrets":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{
					"id": "sec_1", "name": "OURS_KEY", "namespace": "function_env", "key_hint": "…",
					"created_at": "2026-01-01T00:00:00Z",
				},
			}})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// On a shared account, another person's function lacking a secret made diff
// fail for everyone. Only the functions the lockfile records are this stack's.
func TestSecretsDiffIgnoresFunctionsOutsideTheStack(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	server := secretsDiffAccount(t)
	env.SetEnv("NOTTE_API_KEY", "sk-test")
	env.SetEnv("NOTTE_API_URL", server.URL)
	origFormat := outputFormat
	t.Cleanup(func() { outputFormat, stackEnv = origFormat, "" })
	outputFormat, stackEnv = "text", ""

	dir := initInto(t)
	lock := &project.Lock{Version: project.LockVersion}
	lock.Record("hello/main.py", auth.ResolveEnvLabel(server.URL), project.EnvState{FunctionID: "fn_ours"})
	if err := lock.Save(dir); err != nil {
		t.Fatal(err)
	}

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var runErr error
	stdout, stderr := testutil.CaptureOutput(func() { runErr = runStackSecretsDiff(cmd, nil) })
	out := stdout + stderr
	if runErr != nil {
		t.Fatalf("a secret missing for a function outside the stack must not fail diff: %v\n%s", runErr, out)
	}
	if strings.Contains(out, "THEIRS_KEY") || strings.Contains(out, "someone_elses") {
		t.Errorf("diff reported a function outside the stack:\n%s", out)
	}
	if !strings.Contains(out, "OURS_KEY") {
		t.Errorf("diff should report the stack's own secret as satisfied:\n%s", out)
	}
}

// The stack's own missing secret still fails, and only functions in the
// listing that the lockfile records are counted.
func TestRequiredSecretsOnlyCountsTheStacksFunctions(t *testing.T) {
	item := func(id, name, secret string) api.FunctionListItemResponse {
		return api.FunctionListItemResponse{FunctionId: id, Name: &name, RequiredSecrets: &[]string{secret}}
	}
	functions := []api.FunctionListItemResponse{
		item("fn_ours", "hello", "OURS_KEY"),
		item("fn_theirs", "someone_elses", "THEIRS_KEY"),
	}
	required, notFound := requiredSecrets(functions, map[string]string{
		"fn_ours": "hello", "fn_gone": "removed_upstream",
	})
	if got := required["OURS_KEY"]; len(got) != 1 || got[0] != "hello" {
		t.Errorf("OURS_KEY required by %v, want [hello]", got)
	}
	if _, ok := required["THEIRS_KEY"]; ok {
		t.Error("a function outside the stack was counted")
	}
	if len(notFound) != 1 || notFound[0] != "removed_upstream" {
		t.Errorf("notFound = %v, want [removed_upstream]", notFound)
	}
}
