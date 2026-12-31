package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// FunctionGitPreview is the version of a function built from an open pull
// request.
type FunctionGitPreview struct {
	Version  string `json:"version"`
	PRNumber int    `json:"pr_number"`
	GitSHA   string `json:"git_sha"`
	GitRef   string `json:"git_ref"`
}

// FunctionGitStatus says whether a function is a file of a linked GitHub
// repository. When Linked is false the other fields are empty.
type FunctionGitStatus struct {
	Linked           bool                 `json:"linked"`
	GitPath          *string              `json:"git_path"`
	RepoFullName     *string              `json:"repo_full_name"`
	ProductionBranch *string              `json:"production_branch"`
	HealBaseBranch   *string              `json:"heal_base_branch"`
	AutoMergeHeals   bool                 `json:"auto_merge_heals"`
	LatestVersion    string               `json:"latest_version"`
	GitSHA           *string              `json:"git_sha"`
	GitRef           *string              `json:"git_ref"`
	Drift            bool                 `json:"drift"`
	Previews         []FunctionGitPreview `json:"previews"`
}

// FunctionGitPullRequestRequest proposes new code for a linked function.
type FunctionGitPullRequestRequest struct {
	Code  string `json:"code"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
}

// FunctionGitPullRequest is the pull request that carries a proposed change.
// Created is false when an open pull request was updated instead.
type FunctionGitPullRequest struct {
	Number          int     `json:"number"`
	URL             string  `json:"url"`
	Branch          string  `json:"branch"`
	Base            string  `json:"base"`
	HeadSHA         string  `json:"head_sha"`
	Created         bool    `json:"created"`
	AutoMerge       string  `json:"auto_merge"`
	AutoMergeReason *string `json:"auto_merge_reason"`
}

// FunctionGit reads a function's link to a GitHub repository through the
// shared authenticated transport. The git endpoints are kept separate from
// the periodically regenerated client.
func (c *NotteClient) FunctionGit(ctx context.Context, functionID string) (*FunctionGitStatus, *http.Response, []byte, error) {
	var result FunctionGitStatus
	resp, raw, err := c.functionGitRequest(ctx, http.MethodGet, functionID, "", nil, &result)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp, raw, err
	}
	return &result, resp, raw, nil
}

// FunctionGitPullRequest opens a pull request with new code for a linked
// function, or updates the one already open for it.
func (c *NotteClient) FunctionGitPullRequest(ctx context.Context, functionID string, payload FunctionGitPullRequestRequest) (*FunctionGitPullRequest, *http.Response, []byte, error) {
	var result FunctionGitPullRequest
	resp, raw, err := c.functionGitRequest(ctx, http.MethodPost, functionID, "/pull-requests", payload, &result)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp, raw, err
	}
	return &result, resp, raw, nil
}

// functionGitRequest sends one request below /functions/{id}/git and decodes a
// 2xx body into out. Any other status is returned with its body for the caller
// to report.
func (c *NotteClient) functionGitRequest(ctx context.Context, method, functionID, suffix string, payload, out any) (*http.Response, []byte, error) {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, err
		}
		body = bytes.NewReader(encoded)
	}
	segment, err := PathSegment(functionID)
	if err != nil {
		return nil, nil, err
	}
	target := strings.TrimRight(c.BaseURL(), "/") + "/functions/" + segment + "/git" + suffix
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, raw, nil
	}
	return resp, raw, json.Unmarshal(raw, out)
}
