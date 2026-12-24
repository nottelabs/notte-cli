package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// MaxRedirects is how many redirects a request follows before it fails.
const MaxRedirects = 10

// IsLoopbackHost reports whether host (url.URL.Hostname, without brackets) is
// one of the loopback names plain HTTP is allowed on.
func IsLoopbackHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func isLoopbackHTTP(u *url.URL) bool {
	return u.Scheme == "http" && IsLoopbackHost(u.Hostname())
}

// RedirectRefusal returns why a redirect from `from` (the URL that answered,
// not the chain's first URL) to `to` must not be followed, or nil when it may
// be. The rule is the SDKs': HTTPS, or plain HTTP only from one loopback HTTP
// server to another, never as a downgrade from HTTPS, where a 307/308 would
// send the body again in plaintext. Never URL credentials.
func RedirectRefusal(from, to *url.URL) error {
	if to.Scheme != "https" && !(isLoopbackHTTP(to) && isLoopbackHTTP(from)) {
		return fmt.Errorf("refusing to follow a redirect to an insecure URL: %s://%s", to.Scheme, to.Host)
	}
	if to.User != nil {
		return errors.New("refusing to follow a redirect containing URL credentials")
	}
	return nil
}

// CheckRedirect is the API client's http.Client.CheckRedirect: it applies
// RedirectRefusal to every hop and stops after MaxRedirects.
func CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= MaxRedirects {
		return fmt.Errorf("stopped after %d redirects", MaxRedirects)
	}
	return RedirectRefusal(via[len(via)-1].URL, req.URL)
}
