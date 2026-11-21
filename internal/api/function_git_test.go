package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func functionGitTestClient(t *testing.T, h http.HandlerFunc) *NotteClient {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	// A trailing slash on the base URL must not double the path separator.
	client, err := NewClientWithURL("key", server.URL+"/", "")
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestFunctionGitTransport(t *testing.T) {
	client := functionGitTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.EscapedPath() != "/functions/fn%2F1/git" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.EscapedPath())
		}
		if r.Header.Get("Authorization") != "Bearer key" || r.Header.Get("x-notte-request-origin") != "cli" {
			t.Errorf("missing auth or origin headers: %v", r.Header)
		}
		if r.Header.Get("Content-Type") != "" || r.Header.Get(IdempotencyKeyHeader) != "" {
			t.Errorf("a read must not carry a body or an idempotency key: %v", r.Header)
		}
		_, _ = w.Write([]byte(`{"linked":true,"git_path":"functions/price.py","repo_full_name":"acme/functions","production_branch":"main","heal_base_branch":null,"auto_merge_heals":true,"latest_version":"7","git_sha":"0123456789abcdef","git_ref":"refs/heads/main","drift":true,"previews":[{"version":"8","pr_number":12,"git_sha":"fedcba9876543210","git_ref":"refs/pull/12/head"}]}`))
	})

	status, resp, raw, err := client.FunctionGit(context.Background(), "fn/1")
	if err != nil || resp.StatusCode != 200 || len(raw) == 0 {
		t.Fatalf("unexpected response: %v %v", resp, err)
	}
	if !status.Linked || *status.RepoFullName != "acme/functions" || *status.GitPath != "functions/price.py" || *status.ProductionBranch != "main" {
		t.Errorf("unexpected link: %+v", status)
	}
	if status.HealBaseBranch != nil || !status.AutoMergeHeals || status.LatestVersion != "7" || *status.GitSHA != "0123456789abcdef" || !status.Drift {
		t.Errorf("unexpected state: %+v", status)
	}
	if len(status.Previews) != 1 || status.Previews[0] != (FunctionGitPreview{Version: "8", PRNumber: 12, GitSHA: "fedcba9876543210", GitRef: "refs/pull/12/head"}) {
		t.Errorf("unexpected previews: %+v", status.Previews)
	}
}

func TestFunctionGitTransportUnlinked(t *testing.T) {
	client := functionGitTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"linked":false,"git_path":null,"repo_full_name":null,"production_branch":null,"heal_base_branch":null,"auto_merge_heals":false,"latest_version":"3","git_sha":null,"git_ref":null,"drift":false,"previews":[]}`))
	})

	status, _, _, err := client.FunctionGit(context.Background(), "fn_1")
	if err != nil {
		t.Fatal(err)
	}
	if status.Linked || status.RepoFullName != nil || status.GitPath != nil || len(status.Previews) != 0 {
		t.Errorf("unexpected link: %+v", status)
	}
}

func TestFunctionGitPullRequestTransport(t *testing.T) {
	for _, status := range []int{200, 201} {
		calls := 0
		client := functionGitTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Method != http.MethodPost || r.URL.Path != "/functions/fn_1/git/pull-requests" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer key" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get(IdempotencyKeyHeader) == "" {
				t.Errorf("missing auth, content type or idempotency key: %v", r.Header)
			}
			body, _ := io.ReadAll(r.Body)
			var sent map[string]any
			if err := json.Unmarshal(body, &sent); err != nil {
				t.Errorf("invalid body %q: %v", body, err)
			}
			if len(sent) != 2 || sent["code"] != "def run(): ..." || sent["title"] != "Fix" {
				t.Errorf("unexpected body: %s", body)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"number":12,"url":"https://github.com/acme/functions/pull/12","branch":"notte/fn-1","base":"main","head_sha":"0123456789abcdef","created":true,"auto_merge":"off","auto_merge_reason":"disabled for the repository"}`))
		})

		pullRequest, resp, _, err := client.FunctionGitPullRequest(context.Background(), "fn_1", FunctionGitPullRequestRequest{Code: "def run(): ...", Title: "Fix"})
		if err != nil || resp.StatusCode != status || calls != 1 {
			t.Fatalf("unexpected response: %v %v calls=%d", resp, err, calls)
		}
		if pullRequest.Number != 12 || pullRequest.URL != "https://github.com/acme/functions/pull/12" || pullRequest.Branch != "notte/fn-1" || pullRequest.Base != "main" {
			t.Errorf("unexpected pull request: %+v", pullRequest)
		}
		if pullRequest.HeadSHA != "0123456789abcdef" || !pullRequest.Created || pullRequest.AutoMerge != "off" || *pullRequest.AutoMergeReason != "disabled for the repository" {
			t.Errorf("unexpected pull request state: %+v", pullRequest)
		}
	}
}

// A refusal is handed back with its body, never decoded as a result, and a
// write is sent once.
func TestFunctionGitTransportErrors(t *testing.T) {
	for _, status := range []int{404, 409, 429, 503} {
		calls := 0
		client := functionGitTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("X-Error-Class", "FunctionNotLinked")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"detail":"refused","number":12}`))
		})

		pullRequest, resp, raw, err := client.FunctionGitPullRequest(context.Background(), "fn_1", FunctionGitPullRequestRequest{Code: "x"})
		if err != nil || pullRequest != nil {
			t.Fatalf("status %d: error interpreted as success: %+v %v", status, pullRequest, err)
		}
		if resp.StatusCode != status || resp.Header.Get("X-Error-Class") != "FunctionNotLinked" || string(raw) != `{"detail":"refused","number":12}` || calls != 1 {
			t.Errorf("status %d: unexpected response %v %q calls=%d", status, resp.Status, raw, calls)
		}
	}

	client := functionGitTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"detail":"Function not found"}`))
	})
	status, resp, raw, err := client.FunctionGit(context.Background(), "missing")
	if err != nil || status != nil || resp.StatusCode != 404 || string(raw) != `{"detail":"Function not found"}` {
		t.Fatalf("unexpected response: %+v %v %q %v", status, resp, raw, err)
	}
}

func TestFunctionGitTransportInvalidJSON(t *testing.T) {
	client := functionGitTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>`))
	})
	if status, _, _, err := client.FunctionGit(context.Background(), "fn_1"); err == nil || status != nil {
		t.Fatalf("expected a decoding error, got %+v %v", status, err)
	}
}
