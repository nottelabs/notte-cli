package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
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

// SameOrigin reports whether a and b have the same scheme and authority
// (host and port as written).
func SameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// RedirectSendsBody reports whether net/http sends the original request's body
// again on this redirect. It does on a 307 or 308; a 301, 302 or 303 turns a
// POST into a GET without a body.
func RedirectSendsBody(req *http.Request) bool {
	return req.Body != nil && req.Body != http.NoBody
}

// BodyRedirectRefusal returns an error when a redirect would send the
// request's body to an origin other than the ones listed. Request bodies carry
// credentials (function secrets, vault passwords, proxy OAuth secrets,
// cookies, payment details), and the headers net/http drops on another origin
// do not cover them.
func BodyRedirectRefusal(req *http.Request, allowed ...*url.URL) error {
	if !RedirectSendsBody(req) {
		return nil
	}
	for _, origin := range allowed {
		if SameOrigin(origin, req.URL) {
			return nil
		}
	}
	status := 0
	if req.Response != nil {
		status = req.Response.StatusCode
	}
	return fmt.Errorf("refusing to send the request body to another origin on a %d redirect: %s://%s", status, req.URL.Scheme, req.URL.Host)
}

// CheckRedirectURL applies the redirect limit and RedirectRefusal against the
// hop that answered. It does not check the body; callers that allow a body to
// another origin (the function run handoff) apply their own body rule.
func CheckRedirectURL(req *http.Request, via []*http.Request) error {
	if len(via) >= MaxRedirects {
		return fmt.Errorf("stopped after %d redirects", MaxRedirects)
	}
	return RedirectRefusal(via[len(via)-1].URL, req.URL)
}

// CheckRedirect is the API client's http.Client.CheckRedirect: CheckRedirectURL
// for every hop, and a request body never follows a redirect to an origin
// other than the one the request was first sent to.
func CheckRedirect(req *http.Request, via []*http.Request) error {
	if err := CheckRedirectURL(req, via); err != nil {
		return err
	}
	return BodyRedirectRefusal(req, via[0].URL)
}
