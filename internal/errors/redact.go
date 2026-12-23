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
// object until it expires. Tabs and newlines are removed first, as a browser
// does.
//
// Everything before the last `@` that precedes the first `/` is treated as
// userinfo and dropped, even past a `\` (which a browser reads as `/` in an
// http(s) URL), so a password holding a `\` is dropped whole. Dropping too
// much only names the object less exactly (`https://evil.test\@good.test/x`
// becomes `https://good.test/x`); keeping part of a password would print it.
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
	slashes := rest[:len(rest)-len(after)]
	userinfoRegion := after
	if i := strings.Index(after, "/"); i >= 0 {
		userinfoRegion = after[:i]
	}
	if i := strings.LastIndex(userinfoRegion, "@"); i >= 0 {
		after = after[i+1:]
	}
	return head + slashes + after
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
