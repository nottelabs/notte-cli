package cmd

import (
	"context"
	"fmt"
	"net/http"

	apierrors "github.com/nottelabs/notte-cli/internal/errors"
)

// getPresigned sends a GET to a presigned or signed URL the API returned (a
// function's code, a replay video, a network log batch). Its errors name the
// URL without its query: the signature in it lets anyone who reads the error,
// in a terminal or a CI log, fetch the object until it expires.
func getPresigned(ctx context.Context, client *http.Client, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create download request: %w", apierrors.RedactURLError(err))
	}
	resp, err := client.Do(req) //nolint:gosec // the URL comes from the API's response
	if err != nil {
		return nil, apierrors.RedactURLError(err)
	}
	return resp, nil
}
