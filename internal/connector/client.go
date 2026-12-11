package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// The managed-auth routes are hidden from the API's OpenAPI document
// (include_in_schema=False), so the generated client has none of them. These
// are written against ManagedAuthTemplateBundle and
// ManagedAuthTemplateImportResponse in notte-api's managed_auth/models.py.

// Client calls the managed-auth template routes.
type Client struct {
	HTTP    *http.Client
	BaseURL string
	APIKey  string
}

// ImportResult is ManagedAuthTemplateImportResponse.
type ImportResult struct {
	Slug   string `json:"slug"`
	Action string `json:"action"` // create, update or no_change
	DryRun bool   `json:"dry_run"`
	// PreviousRevision is nil when the environment has no template with this
	// slug.
	PreviousRevision  *int     `json:"previous_revision"`
	Revision          int      `json:"revision"`
	MetadataChanges   []string `json:"metadata_changes"`
	LoginChanged      bool     `json:"login_changed"`
	VerifierChanged   bool     `json:"verifier_changed"`
	BundleSHA256      string   `json:"bundle_sha256"`
	TargetStateSHA256 string   `json:"target_state_sha256"`
}

// ContentChanged reports whether the environment holds something other than
// the bundle, revision aside.
func (r *ImportResult) ContentChanged() bool {
	return r.PreviousRevision == nil || len(r.MetadataChanges) > 0 || r.LoginChanged || r.VerifierChanged
}

// Preview is the dry run: what an import would do, and the digest of the
// target's current state that an apply must quote.
func (c *Client) Preview(ctx context.Context, body []byte) (*ImportResult, error) {
	return c.importBundle(ctx, body, url.Values{"dry_run": {"true"}})
}

// Apply imports for real, but only over the state a preview saw. The API
// refuses with 409 when the template changed in between, so a write is never
// based on a diff nobody looked at.
func (c *Client) Apply(ctx context.Context, body []byte, expectedTargetState string) (*ImportResult, error) {
	if expectedTargetState == "" {
		return nil, fmt.Errorf("apply needs the target state digest from a preview")
	}
	return c.importBundle(ctx, body, url.Values{
		"dry_run":                      {"false"},
		"expected_target_state_sha256": {expectedTargetState},
	})
}

func (c *Client) importBundle(ctx context.Context, body []byte, query url.Values) (*ImportResult, error) {
	raw, err := c.do(ctx, http.MethodPost, "/managed-auth/templates/import?"+query.Encode(), body)
	if err != nil {
		return nil, err
	}
	var res ImportResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("POST /managed-auth/templates/import: decode response: %w", err)
	}
	return &res, nil
}

// AdminTemplate is the part of ManagedAuthAdminTemplate a diff shows.
type AdminTemplate map[string]any

// AdminTemplates lists the catalog with every field, for showing the old
// value beside the new one.
func (c *Client) AdminTemplates(ctx context.Context) (map[string]AdminTemplate, error) {
	raw, err := c.do(ctx, http.MethodGet, "/managed-auth/templates/admin", nil)
	if err != nil {
		return nil, err
	}
	var list []AdminTemplate
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("GET /managed-auth/templates/admin: decode response: %w", err)
	}
	out := make(map[string]AdminTemplate, len(list))
	for _, t := range list {
		if slug, ok := t["slug"].(string); ok {
			out[slug] = t
		}
	}
	return out, nil
}

// HTTPError is a refusal from the API, kept whole: the body is the reason.
type HTTPError struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Body)
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.BaseURL, "/")+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, routeOf(path), err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, routeOf(path), err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &HTTPError{Method: method, Path: routeOf(path), Status: resp.StatusCode, Body: apiMessage(raw)}
	}
	return raw, nil
}

func routeOf(path string) string {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		return path[:i]
	}
	return path
}

// apiMessage is the API's own explanation when the body carries one, and the
// body itself otherwise.
func apiMessage(raw []byte) string {
	var body struct {
		Detail  any    `json:"detail"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &body); err == nil {
		if s, ok := body.Detail.(string); ok && s != "" {
			return s
		}
		if body.Message != "" {
			return body.Message
		}
	}
	return strings.TrimSpace(string(raw))
}
