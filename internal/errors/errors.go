package errors

import (
	"fmt"
	"time"
)

// APIError represents an error from the Notte API
type APIError struct {
	Code       string // Error code from API (e.g., "INVALID_REQUEST")
	Message    string // Human-readable message
	StatusCode int    // HTTP status code
	Source     string // Which field caused the error (optional)
	Cause      error  // Underlying error (optional)
}

func (e *APIError) Error() string {
	if e.Source != "" {
		return fmt.Sprintf("API error (%d): %s - %s [%s]", e.StatusCode, e.Code, e.Message, e.Source)
	}
	return fmt.Sprintf("API error (%d): %s - %s", e.StatusCode, e.Code, e.Message)
}

func (e *APIError) Unwrap() error {
	return e.Cause
}

// ValidationError represents client-side input validation failure
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("validation error: %s: %s", e.Field, e.Message)
}

// RateLimitError indicates rate limiting with retry guidance
type RateLimitError struct {
	// RetryAfter is how long to wait before retrying. Zero means the server
	// did not say, and the message then gives no time.
	RetryAfter time.Duration
	Message    string // The actual error message from the API
	// Capacity marks a workspace that is busy with other work rather than
	// over a request rate. Its message is printed as the API wrote it.
	Capacity bool
}

func (e *RateLimitError) Error() string {
	var msg string
	switch {
	case e.Capacity && e.Message != "":
		msg = e.Message
	case e.Capacity:
		msg = "workspace is at capacity, wait for active work to finish"
	case e.Message != "":
		msg = "rate limit exceeded: " + e.Message
	default:
		msg = "rate limit exceeded: too many requests"
	}
	if e.RetryAfter > 0 {
		msg += " (retry after " + formatWait(e.RetryAfter) + ")"
	}
	return msg
}

// formatWait writes a wait in whole seconds under a minute and whole minutes
// otherwise, in the singular for one.
func formatWait(d time.Duration) string {
	if seconds := int(d.Seconds()); seconds < 60 {
		return pluralize(seconds, "second")
	}
	return pluralize(int(d.Minutes()), "minute")
}

func pluralize(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// PlanLimitError is a refusal because the account's plan allows no more of a
// resource, such as active sessions or vaults, or its credits are used up. Retrying does not help until
// something is closed or the plan changes, so it carries no retry time.
type PlanLimitError struct {
	Message    string // The API's message, which says what to close or upgrade
	StatusCode int
}

func (e *PlanLimitError) Error() string {
	if e.Message == "" {
		return "plan limit reached: close some resources or upgrade your plan"
	}
	return e.Message
}

// AuthError represents authentication/authorization failures
type AuthError struct {
	Reason     string // "expired", "invalid", "missing", "forbidden"
	Message    string // Detailed error message from the API
	StatusCode int    // HTTP status code (401 or 403)
	Hint       string // What to do about it, written by the CLI (optional)
}

func (e *AuthError) Error() string {
	msg := "authentication error: " + e.Reason
	if e.Message != "" {
		msg += " - " + e.Message
	}
	if e.Hint != "" {
		msg += " (" + e.Hint + ")"
	}
	return msg
}

// CircuitBreakerError indicates the circuit breaker is open
type CircuitBreakerError struct {
	OpenUntil time.Time
}

func (e *CircuitBreakerError) Error() string {
	remaining := time.Until(e.OpenUntil)
	if remaining < 0 {
		remaining = 0
	}
	return fmt.Sprintf("service unavailable: circuit breaker open, retry in %s", remaining.Round(time.Second))
}

// IsRetryable returns true if the error is potentially recoverable via retry
func IsRetryable(err error) bool {
	switch e := err.(type) {
	case *RateLimitError:
		return true
	case *APIError:
		// Only 5xx errors are retryable
		return e.StatusCode >= 500 && e.StatusCode < 600
	default:
		return false
	}
}
