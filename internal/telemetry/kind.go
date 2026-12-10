package telemetry

import (
	"context"
	"errors"
	"net"
	"net/url"

	apierrors "github.com/nottelabs/notte-cli/internal/errors"
)

// Kinds sort failures for alerting: a user mistake, a failing API, or a bug in
// the CLI itself.
const (
	KindUser = "user" // bad input, a 4xx answer, a refused key
	KindAPI  = "api"  // a 5xx answer, a timeout, a network failure
	KindBug  = "bug"  // anything else
)

// userCodes are the CLI's error codes (the JSON error "code") that always mean
// the caller has something to change.
var userCodes = map[string]bool{
	"usage":                 true,
	"confirmation_required": true,
	"unauthorized":          true,
	"rate_limited":          true,
	"plan_limit":            true,
	"not_found":             true,
	"run_failed":            true, // the user's own function failed
}

// Kind classifies err, given the CLI's error code for it.
func Kind(err error, code string) string {
	if userCodes[code] {
		return KindUser
	}
	var apiErr *apierrors.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 {
		if apiErr.StatusCode >= 500 {
			return KindAPI
		}
		return KindUser
	}
	var validation *apierrors.ValidationError
	if errors.As(err, &validation) {
		return KindUser
	}
	var breaker *apierrors.CircuitBreakerError
	var netErr net.Error
	var urlErr *url.Error
	if errors.As(err, &breaker) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &netErr) || errors.As(err, &urlErr) {
		return KindAPI
	}
	return KindBug
}
