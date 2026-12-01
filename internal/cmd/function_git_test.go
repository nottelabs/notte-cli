package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/config"
	apierrors "github.com/nottelabs/notte-cli/internal/errors"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

const (
	functionGitPath         = "/functions/" + functionIDTest + "/git"
	functionPullRequestPath = functionGitPath + "/pull-requests"

	functionGitLinkedJSON   = `{"linked":true,"git_path":"functions/price.py","repo_full_name":"acme/functions","production_branch":"main","heal_base_branch":"main","auto_merge_heals":false,"latest_version":"7","git_sha":"0123456789abcdef","git_ref":"refs/heads/main","drift":true,"previews":[{"version":"8","pr_number":12,"git_sha":"fedcba9876543210","git_ref":"refs/pull/12/head"},{"version":"9","pr_number":14,"git_sha":"abc","git_ref":"refs/pull/14/head"}],"added_later":"kept"}`
	functionGitUnlinkedJSON = `{"linked":false,"git_path":null,"repo_full_name":null,"production_branch":null,"heal_base_branch":null,"auto_merge_heals":false,"latest_version":"3","git_sha":null,"git_ref":null,"drift":false,"previews":[]}`
	functionPullRequestJSON = `{"number":12,"url":"https://github.com/acme/functions/pull/12","branch":"notte/fn-123","base":"main","head_sha":"0123456789abcdef","created":true,"auto_merge":"off","auto_merge_reason":"auto-merge is disabled for the repository","added_later":"kept"}`
)

// setupFunctionGitTest points the CLI at a mock API with the given output
// format and resets the pull-request flags.
func setupFunctionGitTest(t *testing.T, format string) *testutil.MockServer {
	t.Helper()
	server := setupFunctionTest(t)
	t.Setenv("FORCE_HYPERLINK", "0")

	origFormat, origNoColor := outputFormat, noColor
	origFile, origTitle, origBody := functionPullRequestFile, functionPullRequestTitle, functionPullRequestBody
	outputFormat, noColor = format, true
	functionPullRequestFile, functionPullRequestTitle, functionPullRequestBody = "", "", ""
	t.Cleanup(func() {
		outputFormat, noColor = origFormat, origNoColor
		functionPullRequestFile, functionPullRequestTitle, functionPullRequestBody = origFile, origTitle, origBody
	})
	return server
}

func functionGitTestCommand() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	return cmd
}

func writeFunctionFile(t *testing.T, code string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workflow.py")
	if err := os.WriteFile(path, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFunctionGit_Linked(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	server.AddResponse(functionGitPath, 200, functionGitLinkedJSON)

	stdout, _ := testutil.CaptureOutput(func() {
		if err := runFunctionGit(functionGitTestCommand(), nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	assertLines(t, stdout,
		"Function fn_123",
		"  GitHub              linked",
		"  Repository          acme/functions",
		"  File                functions/price.py",
		"  Production branch   main",
		"  Live version        v7 at 0123456",
		"  Live code           not deployed from the repository",
		"  Previews            v8  pull request #12  fedcba9",
		"                      v9  pull request #14  abc",
		"Next: notte functions pull-request --function-id fn_123 --file <path>",
	)

	requests := server.Requests(functionGitPath)
	if len(requests) != 1 {
		t.Fatalf("got %d requests, want 1", len(requests))
	}
	if requests[0].Method != "GET" || requests[0].Body != "" {
		t.Errorf("unexpected request %s with body %q", requests[0].Method, requests[0].Body)
	}
	if got := requests[0].Headers.Get("Authorization"); got != "Bearer test-key" {
		t.Errorf("Authorization = %q", got)
	}
}

func TestFunctionGit_LinkedInSync(t *testing.T) {
	text, buf := plainText()
	repo, path, branch, ref, sha := "acme/functions", "price.py", "release", "main", "0123456789abcdef"
	err := viewFunctionGit(text, "fn-1", &api.FunctionGitStatus{
		Linked: true, RepoFullName: &repo, GitPath: &path, ProductionBranch: &branch, LatestVersion: "7", GitSHA: &sha, GitRef: &ref,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertLines(t, buf.String(),
		"Function fn-1",
		"  GitHub              linked",
		"  Repository          acme/functions",
		"  File                price.py",
		"  Production branch   release",
		"  Live version        v7 at 0123456",
		"  Live code           deployed from main",
		"  Previews            none",
		"Next: notte functions pull-request --function-id fn-1 --file <path>",
	)
}

func TestFunctionGit_Unlinked(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	server.AddResponse(functionGitPath, 200, functionGitUnlinkedJSON)

	stdout, _ := testutil.CaptureOutput(func() {
		if err := runFunctionGit(functionGitTestCommand(), nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	assertLines(t, stdout,
		"Function fn_123",
		"  GitHub   not linked",
		"Next: notte functions update --function-id fn_123 --file <path>",
	)
}

// JSON mode prints the API's own document, including fields this version of
// the CLI does not know.
func TestFunctionGit_JSON(t *testing.T) {
	for name, body := range map[string]string{"linked": functionGitLinkedJSON, "unlinked": functionGitUnlinkedJSON} {
		t.Run(name, func(t *testing.T) {
			server := setupFunctionGitTest(t, "json")
			server.AddResponse(functionGitPath, 200, body)

			stdout, _ := testutil.CaptureOutput(func() {
				if err := runFunctionGit(functionGitTestCommand(), nil); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})

			if strings.TrimSpace(stdout) != body {
				t.Errorf("got %s\nwant %s", stdout, body)
			}
		})
	}
}

func TestFunctionGit_NotFound(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	server.AddResponse(functionGitPath, 404, `{"detail":"Function not found"}`)

	err := runFunctionGit(functionGitTestCommand(), nil)
	var apiErr *apierrors.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 404 || apiErr.Message != "Function not found" {
		t.Fatalf("got %v, want the API's 404", err)
	}
	if code, exit := classifyError(err); code != "not_found" || exit != ExitNotFound {
		t.Errorf("classified as %s (%d)", code, exit)
	}
}

func TestFunctionGit_RequiresFunctionID(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	functionID = ""
	t.Setenv(config.EnvFunctionID, "")
	config.SetTestConfigDir(t.TempDir())
	t.Cleanup(func() { config.SetTestConfigDir("") })

	for name, run := range map[string]func(*cobra.Command, []string) error{"git": runFunctionGit, "pull-request": runFunctionPullRequest} {
		err := run(functionGitTestCommand(), nil)
		if code, _ := classifyError(err); err == nil || code != "usage" {
			t.Errorf("%s: got %v, want a usage error", name, err)
		}
	}
	if len(server.AllRequests()) != 0 {
		t.Error("a request was sent without a function ID")
	}
}

func TestFunctionPullRequest_Opened(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	server.AddResponse(functionPullRequestPath, 201, functionPullRequestJSON)
	functionPullRequestFile = writeFunctionFile(t, "def run():\n    return 1\n")
	functionPullRequestTitle = "Handle empty results"
	functionPullRequestBody = "Returns [] instead of raising."

	stdout, _ := testutil.CaptureOutput(func() {
		if err := runFunctionPullRequest(functionGitTestCommand(), nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	assertLines(t, stdout,
		"Opened pull request #12 for function fn_123",
		"  URL          https://github.com/acme/functions/pull/12",
		"  Branch       notte/fn-123",
		"  Base         main",
		"  Commit       0123456",
		"  Auto-merge   off (auto-merge is disabled for the repository)",
		"Next: notte functions git --function-id fn_123",
	)

	requests := server.Requests(functionPullRequestPath)
	if len(requests) != 1 {
		t.Fatalf("got %d requests, want 1", len(requests))
	}
	if requests[0].Method != "POST" {
		t.Errorf("method = %s, want POST", requests[0].Method)
	}
	if got := requests[0].Headers.Get("Authorization"); got != "Bearer test-key" {
		t.Errorf("Authorization = %q", got)
	}
	if got := requests[0].Headers.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(requests[0].Body), &body); err != nil {
		t.Fatalf("parsing body %q: %v", requests[0].Body, err)
	}
	want := map[string]any{"code": "def run():\n    return 1\n", "title": "Handle empty results", "body": "Returns [] instead of raising."}
	if len(body) != len(want) {
		t.Errorf("body = %v, want %v", body, want)
	}
	for key, value := range want {
		if body[key] != value {
			t.Errorf("body[%q] = %v, want %v", key, body[key], value)
		}
	}
}

// Without --title and --body the request carries the code alone, and a 200
// means an open pull request was updated.
func TestFunctionPullRequest_Updated(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	server.AddResponse(functionPullRequestPath, 200, `{"number":12,"url":"https://github.com/acme/functions/pull/12","branch":"notte/fn-123","base":"main","head_sha":"fedcba9876543210","created":false,"auto_merge":"enabled","auto_merge_reason":null}`)
	functionPullRequestFile = writeFunctionFile(t, "def run(): ...")

	stdout, _ := testutil.CaptureOutput(func() {
		if err := runFunctionPullRequest(functionGitTestCommand(), nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	assertLines(t, stdout,
		"Updated pull request #12 for function fn_123",
		"  URL          https://github.com/acme/functions/pull/12",
		"  Branch       notte/fn-123",
		"  Base         main",
		"  Commit       fedcba9",
		"  Auto-merge   enabled",
		"Next: notte functions git --function-id fn_123",
	)

	requests := server.Requests(functionPullRequestPath)
	if len(requests) != 1 {
		t.Fatalf("got %d requests, want 1", len(requests))
	}
	if requests[0].Body != `{"code":"def run(): ..."}` {
		t.Errorf("body = %s", requests[0].Body)
	}
}

func TestFunctionPullRequest_JSON(t *testing.T) {
	server := setupFunctionGitTest(t, "json")
	server.AddResponse(functionPullRequestPath, 201, functionPullRequestJSON)
	functionPullRequestFile = writeFunctionFile(t, "def run(): ...")

	stdout, _ := testutil.CaptureOutput(func() {
		if err := runFunctionPullRequest(functionGitTestCommand(), nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if strings.TrimSpace(stdout) != functionPullRequestJSON {
		t.Errorf("got %s\nwant %s", stdout, functionPullRequestJSON)
	}
}

func TestFunctionPullRequest_Errors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		class   string
		body    string
		want    []string
		code    string
		limited bool
	}{
		{
			name: "not linked", status: 409, class: "FunctionNotLinked",
			body: `{"detail":"Function is not linked to a repository.","status":409,"message":"Function is not linked to a repository."}`,
			want: []string{"Function is not linked to a repository (", "not linked to a GitHub repository", "notte functions update --file <path>"},
			code: "api_error",
		},
		{
			name: "no change", status: 409, class: "FunctionGitNoChange",
			body: `{"detail":"No change"}`,
			want: []string{"No change (", "identical to the function's code on the base branch"},
			code: "api_error",
		},
		{
			name: "heal branch in use", status: 409, class: "FunctionGitHealBranchInUse",
			body: `{"detail":"Branch in use"}`,
			want: []string{"Branch in use (", "commits or a pull request that Notte did not make", "delete the branch"},
			code: "api_error",
		},
		{
			name: "base changed", status: 409, class: "FunctionGitPullRequestBaseChanged",
			body: `{"detail":"Base changed"}`,
			want: []string{"Base changed (", "targets another base branch"},
			code: "api_error",
		},
		{
			name: "conflict", status: 409, class: "FunctionGitPullRequestConflict",
			body: `{"detail":"Conflict"}`,
			want: []string{"Conflict (", "retry first"},
			code: "api_error",
		},
		{
			name: "rate limited", status: 429,
			body:    `{"detail":"Slow down"}`,
			want:    []string{"rate limit exceeded", "too many pull requests for this function in the last hour - Slow down", "(retry after 60 minutes)"},
			code:    "rate_limited",
			limited: true,
		},
		{
			name: "not configured", status: 503,
			body: `{"detail":"GitHub is not configured."}`,
			want: []string{"GitHub is not configured (", "GitHub linking is not configured on this server"},
			code: "api_error",
		},
		{
			name: "another conflict keeps the API's message", status: 409, class: "SomethingElse",
			body: `{"detail":"Another refusal."}`,
			want: []string{"Another refusal."},
			code: "api_error",
		},
		{
			name: "an empty body still explains itself", status: 409, class: "FunctionNotLinked",
			want: []string{"not linked to a GitHub repository"},
			code: "api_error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := setupFunctionGitTest(t, "text")
			headers := map[string]string{"Content-Type": "application/json"}
			if tt.class != "" {
				headers[errorClassHeader] = tt.class
			}
			server.AddResponseWithHeaders(functionPullRequestPath, tt.status, tt.body, headers)
			functionPullRequestFile = writeFunctionFile(t, "def run(): ...")

			var err error
			stdout, _ := testutil.CaptureOutput(func() {
				err = runFunctionPullRequest(functionGitTestCommand(), nil)
			})
			if err == nil {
				t.Fatal("expected an error")
			}
			if stdout != "" {
				t.Errorf("a refusal printed %q", stdout)
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err.Error(), want)
				}
			}
			if code, _ := classifyError(err); code != tt.code {
				t.Errorf("classified as %s, want %s", code, tt.code)
			}
			var apiErr *apierrors.APIError
			var rateLimit *apierrors.RateLimitError
			if tt.limited {
				if !errors.As(err, &rateLimit) {
					t.Errorf("got %T, want a rate limit error", err)
				}
			} else if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.status {
				t.Errorf("got %v, want an API error with status %d", err, tt.status)
			}
			// A refused write is not sent again.
			if got := len(server.Requests(functionPullRequestPath)); got != 1 {
				t.Errorf("got %d requests, want 1", got)
			}
		})
	}
}

// A Retry-After the API sends wins over the rate limit's one-hour window.
func TestFunctionPullRequest_RateLimitRetryAfter(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	server.AddResponseWithHeaders(functionPullRequestPath, 429, `{"detail":"Slow down"}`,
		map[string]string{"Content-Type": "application/json", "Retry-After": "30"})
	functionPullRequestFile = writeFunctionFile(t, "def run(): ...")

	err := runFunctionPullRequest(functionGitTestCommand(), nil)
	var rateLimit *apierrors.RateLimitError
	if !errors.As(err, &rateLimit) || rateLimit.RetryAfter != 30*time.Second {
		t.Fatalf("got %v, want a rate limit retried after 30 seconds", err)
	}
}

// `functions git` explains a classed refusal the same way, but a rate limit on
// a read is the API's own and says nothing about pull requests.
func TestFunctionGit_Errors(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	server.AddResponseWithHeaders(functionGitPath, 409, `{"detail":"Not linked."}`, map[string]string{errorClassHeader: "FunctionNotLinked"})

	err := runFunctionGit(functionGitTestCommand(), nil)
	var apiErr *apierrors.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "FunctionNotLinked" || !strings.Contains(apiErr.Message, "notte functions update") {
		t.Fatalf("got %v, want the hinted refusal", err)
	}

	server.AddResponse(functionGitPath, 429, `{"detail":"Slow down"}`)
	err = runFunctionGit(functionGitTestCommand(), nil)
	var rateLimit *apierrors.RateLimitError
	if !errors.As(err, &rateLimit) || rateLimit.Message != "Slow down" {
		t.Fatalf("got %v, want the API's rate limit", err)
	}
}

func TestFunctionPullRequest_FileNotFound(t *testing.T) {
	server := setupFunctionGitTest(t, "text")
	functionPullRequestFile = filepath.Join(t.TempDir(), "missing.py")

	err := runFunctionPullRequest(functionGitTestCommand(), nil)
	if err == nil || !strings.Contains(err.Error(), "failed to open file") || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v, want a file error", err)
	}
	if len(server.AllRequests()) != 0 {
		t.Error("a request was sent without a file to propose")
	}
}

func TestFunctionPullRequest_RequiresFile(t *testing.T) {
	server := setupFunctionGitTest(t, "text")

	err := runFunctionPullRequest(functionGitTestCommand(), nil)
	if code, exit := classifyError(err); err == nil || code != "usage" || exit != ExitUsage {
		t.Fatalf("got %v, want a usage error", err)
	}
	if len(server.AllRequests()) != 0 {
		t.Error("a request was sent without --file")
	}
}

func TestFunctionGitCommandsAreRegistered(t *testing.T) {
	for name, flags := range map[string][]string{
		"git":          {"function-id"},
		"pull-request": {"function-id", "file", "title", "body"},
	} {
		found, _, err := functionsCmd.Find([]string{name})
		if err != nil || found.Name() != name {
			t.Fatalf("functions %s is not a command: %v", name, err)
		}
		for _, flag := range flags {
			if found.Flags().Lookup(flag) == nil {
				t.Errorf("functions %s has no --%s flag", name, flag)
			}
		}
	}
}

// The help is published as the CLI reference: it has to say when to open a
// pull request rather than update, and what the pull request gives back.
func TestFunctionPullRequestHelpSaysWhenToUseIt(t *testing.T) {
	help := strings.Join(strings.Fields(functionsPullRequestCmd.Long), " ")
	for _, want := range []string{
		"linked to a GitHub repository",
		"instead of `notte functions update`",
		"proposed as a pull request rather than deployed",
		"preview version",
		"before it is merged",
		"`notte functions run --version <version>`",
		"`notte functions git`",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("pull-request help does not mention %q", want)
		}
	}
	// The help names a flag of another command, which has to exist.
	if functionsRunCmd.Flags().Lookup("version") == nil {
		t.Error("pull-request help names a `functions run --version` flag that does not exist")
	}
}
