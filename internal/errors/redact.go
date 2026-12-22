package errors

import (
	stderrors "errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	tabOrNewline = regexp.MustCompile(`[\t\n\r]`)
	urlScheme    = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]*:`)
)

// RedactURL is rawURL as an error message may name it: without its query,
// fragment and userinfo.
//
// A presigned or signed URL (object storage, a download link) is a bearer
// credential: its signature sits in the query (X-Amz-Signature=...,
// Signature=..., token=...), and a URL's userinfo is a password. Whoever reads
// an error that holds the whole URL, in a terminal or a CI log, can fetch the
// object until it expires. `\` separates the authority like `/` does and tabs
// and newlines are removed, as a browser reads the URL, so no spelling of it
// keeps its query or userinfo.
func RedactURL(rawURL string) string {
	raw := tabOrNewline.ReplaceAllString(strings.TrimFunc(rawURL, func(r rune) bool { return r <= ' ' }), "")
	// Cut at the first `?` or `#`: whatever a parser reads as the query or
	// fragment starts after it.
	base := raw
	if i := strings.IndexAny(base, "?#"); i >= 0 {
		base = base[:i]
	}
	head := urlScheme.FindString(base)
	rest := base[len(head):]
	if head != "" && !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, `\`) {
		// No `//` after the "scheme": in `user:pass@host/path` it is the user
		// name, part of the userinfo.
		head, rest = "", base
	}
	after := strings.TrimLeft(rest, `/\`)
	authority, path := after, ""
	if i := strings.IndexAny(after, `/\`); i >= 0 {
		authority, path = after[:i], after[i:]
	}
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		authority = authority[i+1:]
	}
	return head + rest[:len(rest)-len(after)] + authority + path
}

// RedactURLError returns the *url.Error that err is, as net/http returns it,
// naming its URL through RedactURL. net/http writes the whole request URL into
// its errors (`Get "https://...?X-Amz-Signature=...": dial tcp ...`), so every
// request to a presigned or signed URL passes its error through this before
// wrapping it.
func RedactURLError(err error) error {
	var urlErr *url.Error
	if !stderrors.As(err, &urlErr) {
		return err
	}
	return &url.Error{Op: urlErr.Op, URL: RedactURL(urlErr.URL), Err: urlErr.Err}
}
