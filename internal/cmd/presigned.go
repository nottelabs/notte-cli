package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/nottelabs/notte-cli/internal/api"
	apierrors "github.com/nottelabs/notte-cli/internal/errors"
)

// errPresignedRedirect is returned for a presigned URL that answers with a
// redirect. Object storage serves a presigned object itself, so a redirect
// means the URL or the answer is not what the API meant to hand out.
var errPresignedRedirect = errors.New("refusing to follow a redirect from a presigned download URL")

// getPresigned sends a GET to a presigned or signed URL the API returned (a
// function's code, a replay video, a network log batch). The URL must be
// HTTPS, or plain HTTP on a loopback name for local development, with no URL
// credentials, and no redirect is followed, whatever the client's own policy:
// the rule of the SDKs' storage downloads. Its errors name the URL without its
// query: the signature in it lets anyone who reads the error, in a terminal or
// a CI log, fetch the object until it expires.
func getPresigned(ctx context.Context, client *http.Client, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create download request: %w", apierrors.RedactURLError(err))
	}
	if err := checkPresignedURL(req.URL); err != nil {
		return nil, err
	}
	noRedirects := *client
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return errPresignedRedirect }
	resp, err := noRedirects.Do(req) //nolint:gosec // the URL comes from the API's response and passed checkPresignedURL
	if err != nil {
		return nil, apierrors.RedactURLError(err)
	}
	return resp, nil
}

func checkPresignedURL(u *url.URL) error {
	if u.Scheme != "https" && (u.Scheme != "http" || !api.IsLoopbackHost(u.Hostname())) {
		return fmt.Errorf("refusing to download from an insecure URL: %s://%s", u.Scheme, u.Host)
	}
	if u.User != nil {
		return errors.New("refusing to download from a URL containing credentials")
	}
	return nil
}
