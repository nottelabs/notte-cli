package api

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/url"
	"time"

	notteErrors "github.com/nottelabs/notte-cli/internal/errors"
)

const DefaultBaseURL = "https://api.notte.cc"

// NotteClient wraps the generated client with auth and resilience
type NotteClient struct {
	client         *ClientWithResponses
	httpClient     *http.Client
	baseURL        string
	apiKey         string
	requestOrigin  string
	retryConfig    *RetryConfig
	circuitBreaker *CircuitBreaker
}

// NotteClientOption configures the NotteClient
type NotteClientOption func(*NotteClient)

// WithRetryConfig sets custom retry configuration
func WithRetryConfig(cfg *RetryConfig) NotteClientOption {
	return func(c *NotteClient) {
		c.retryConfig = cfg
	}
}

// WithCircuitBreaker sets custom circuit breaker
func WithCircuitBreaker(cb *CircuitBreaker) NotteClientOption {
	return func(c *NotteClient) {
		c.circuitBreaker = cb
	}
}

// WithRequestOrigin sets a custom value for the x-notte-request-origin header
func WithRequestOrigin(origin string) NotteClientOption {
	return func(c *NotteClient) {
		c.requestOrigin = origin
	}
}

// NewClient creates a new Notte API client
func NewClient(apiKey string, opts ...NotteClientOption) (*NotteClient, error) {
	return NewClientWithURL(apiKey, DefaultBaseURL, "", opts...)
}

// NewClientWithURL creates a client with custom base URL
func NewClientWithURL(apiKey, baseURL, version string, opts ...NotteClientOption) (*NotteClient, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("API key is required")
	}

	apiURL, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid API URL: %w", err)
	}

	nc := &NotteClient{
		baseURL:        baseURL,
		apiKey:         apiKey,
		requestOrigin:  "cli",
		retryConfig:    DefaultRetryConfig(),
		circuitBreaker: NewCircuitBreaker(5, 30*time.Second),
	}

	// Apply options
	for _, opt := range opts {
		opt(nc)
	}

	// Create HTTP client with TLS 1.2+ and connection pooling
	nc.httpClient = &http.Client{
		Timeout: 45 * time.Second,
		// net/http follows a redirect from HTTPS to plain HTTP by default, and
		// sends a 307/308's body again there.
		CheckRedirect: CheckRedirect,
		Transport: &resilientTransport{
			apiOrigin:      apiURL,
			apiKey:         apiKey,
			version:        version,
			requestOrigin:  nc.requestOrigin,
			retryConfig:    nc.retryConfig,
			circuitBreaker: nc.circuitBreaker,
			base: &http.Transport{
				// Honor HTTP(S)_PROXY / NO_PROXY like http.DefaultTransport does.
				Proxy: http.ProxyFromEnvironment,
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS12,
				},
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 10,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}

	client, err := NewClientWithResponses(baseURL, WithHTTPClient(nc.httpClient))
	if err != nil {
		return nil, fmt.Errorf("failed to create client: %w", err)
	}

	nc.client = client
	return nc, nil
}

// AcceptRunStatusesHeader lists the function run statuses this client
// understands beyond closed, active and failed.
const AcceptRunStatusesHeader = "x-notte-accept-run-statuses"

// resilientTransport wraps http.RoundTripper with auth, retry, and circuit breaker
type resilientTransport struct {
	apiOrigin      *url.URL
	apiKey         string
	version        string
	requestOrigin  string
	retryConfig    *RetryConfig
	circuitBreaker *CircuitBreaker
	base           http.RoundTripper
}

func (t *resilientTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// No API route has a dot segment: one comes from an ID that skipped
	// PathSegment, and resolving it would reach another route of the server.
	if hasDotSegment(req.URL.EscapedPath()) {
		return nil, fmt.Errorf("request path %q contains a dot segment, which would reach another route", req.URL.EscapedPath())
	}

	// Check circuit breaker
	if !t.circuitBreaker.Allow() {
		return nil, &notteErrors.CircuitBreakerError{
			OpenUntil: t.circuitBreaker.OpenUntil(),
		}
	}

	// Work on a copy: transports must not mutate the caller's request headers.
	req = req.Clone(req.Context())
	// Redirects to signed storage URLs must not receive the API bearer token.
	// Compare scheme and authority (including port), not just the hostname.
	if t.apiOrigin == nil || (req.URL.Scheme == t.apiOrigin.Scheme && req.URL.Host == t.apiOrigin.Host) {
		req.Header.Set("Authorization", "Bearer "+t.apiKey)
		req.Header.Set("x-notte-request-origin", t.requestOrigin)
		req.Header.Set("x-notte-sdk-version", t.version)
		// Opt in to the "rejected" function run status, as the Python SDK
		// does. A caller that sends x-notte-sdk-version without it is shown
		// rejected runs as "failed".
		req.Header.Set(AcceptRunStatusesHeader, "rejected")
		AddIdempotencyKey(req)
	} else {
		req.Header.Del("Authorization")
		req.Header.Del("x-notte-request-origin")
		req.Header.Del("x-notte-sdk-version")
		req.Header.Del(AcceptRunStatusesHeader)
		req.Header.Del(IdempotencyKeyHeader)
	}

	// Execute with retry
	resp, err := t.doWithRetry(req)
	if err != nil {
		t.circuitBreaker.RecordFailure()
		return nil, err
	}

	// Record success/failure for circuit breaker
	if resp.StatusCode >= 500 {
		t.circuitBreaker.RecordFailure()
	} else {
		t.circuitBreaker.RecordSuccess()
	}

	return resp, nil
}

func (t *resilientTransport) doWithRetry(req *http.Request) (*http.Response, error) {
	var resp *http.Response
	var err error

	for attempt := 0; attempt <= t.retryConfig.MaxRetries; attempt++ {
		if err := req.Context().Err(); err != nil {
			return nil, err
		}

		// Clone request for each attempt
		reqCopy := cloneRequest(req)

		resp, err = t.base.RoundTrip(reqCopy)
		if err != nil {
			// Network error - retry for idempotent methods
			if !isIdempotent(req.Method) {
				return nil, err
			}
			if attempt < t.retryConfig.MaxRetries {
				sleepWithContext(req.Context(), t.retryConfig.Backoff(attempt))
				continue
			}
			return nil, err
		}

		// Check if we should retry based on status
		if !t.retryConfig.ShouldRetry(resp.StatusCode, req.Method, attempt) {
			return resp, nil
		}

		// Close response body before retry
		_ = resp.Body.Close()

		// Sleep before retry
		if attempt < t.retryConfig.MaxRetries {
			sleepWithContext(req.Context(), t.retryConfig.Backoff(attempt))
		}
	}

	return resp, err
}

// cloneRequest creates a shallow copy of the request
func cloneRequest(req *http.Request) *http.Request {
	reqCopy := req.Clone(req.Context())
	// Copy headers since Clone doesn't deep copy them
	reqCopy.Header = req.Header.Clone()

	// Fix: If GetBody is available, use it to get a fresh body for the retry
	if reqCopy.GetBody != nil {
		body, err := reqCopy.GetBody()
		if err == nil {
			reqCopy.Body = body
		}
	}

	return reqCopy
}

// Client returns the underlying generated client for direct access
func (c *NotteClient) Client() *ClientWithResponses {
	return c.client
}

// HTTPClient returns the underlying HTTP client for making raw requests
// This client includes authentication, retry logic, and circuit breaker
func (c *NotteClient) HTTPClient() *http.Client {
	return c.httpClient
}

// BaseURL returns the base URL for the API
func (c *NotteClient) BaseURL() string {
	return c.baseURL
}

// APIKey returns the API key used by the client
func (c *NotteClient) APIKey() string {
	return c.apiKey
}

// Context helper for commands
func DefaultContext() context.Context {
	return context.Background()
}
