package telemetry

import (
	"os"
	"regexp"
	"strings"
	"unicode"
)

// Error messages can carry what the user typed or what is on their machine:
// flag values, file paths, URLs, emails and keys. Scrub replaces each with a
// placeholder before an event leaves the machine. It is applied to every
// message and exception value by the client's BeforeSend, so nothing can skip it.

var (
	// A URL with a scheme, up to the next space or quote: the host can name a
	// site the user visits, the query string can hold a token.
	urlPattern = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	email      = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	// Quoted text is almost always echoed input: a flag value, a profile or
	// file name. Straight and typographic double quotes, and single quotes.
	doubleQuoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|“[^”]*”`)
	singleQuoted = regexp.MustCompile(`(^|[\s(=:,\[])'[^']*'`)
	// Absolute paths: Unix (/…, ~/…) and Windows (C:\…). A Unix path starts
	// after a delimiter so "4xx/5xx" or "and/or" stay as they are.
	unixPath    = regexp.MustCompile(`(^|[\s(=:,\[])(?:~|\$HOME)?/[^\s"'(),\]]+`)
	windowsPath = regexp.MustCompile(`(?i)\b[a-z]:\\[^\s"'(),\]]*`)
	// A path with spaces ("Application Support") continues past the first
	// match; so does any relative path with two or more separators.
	pathTail     = regexp.MustCompile(`<path>(?:\s+[^\s"'(),\]]*[/\\][^\s"'(),\]]*)+`)
	relativePath = regexp.MustCompile(`[^\s"'(),\[\]<>]+[/\\][^\s"'(),\[\]<>]+[/\\][^\s"'(),\]<>]+`)
	uuidPattern  = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	// Key-shaped values: a known key prefix, or a run of 16 or more base64,
	// base64url or hex characters with digits and letters (words have no digits).
	keyPrefix = regexp.MustCompile(`\b(?:sk|pk|rk|nk|notte|ghp|gho|ghs|xox[abpr])[-_][A-Za-z0-9_-]{8,}`)
	longToken = regexp.MustCompile(`[A-Za-z0-9+/_=-]{16,}`)
)

// Scrub returns s with URLs, emails, quoted text, paths, IDs and anything
// key-shaped replaced by placeholders.
func Scrub(s string) string {
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		s = strings.ReplaceAll(s, home, "~")
	}
	s = replaceKeepingPunctuation(urlPattern, s, "<url>")
	s = email.ReplaceAllString(s, "<email>")
	s = doubleQuoted.ReplaceAllString(s, "<s>")
	s = singleQuoted.ReplaceAllString(s, "${1}<s>")
	s = replaceKeepingPunctuation(unixPath, s, "<path>")
	s = replaceKeepingPunctuation(windowsPath, s, "<path>")
	s = replaceKeepingPunctuation(pathTail, s, "<path>")
	s = replaceKeepingPunctuation(relativePath, s, "<path>")
	s = uuidPattern.ReplaceAllString(s, "<id>")
	s = keyPrefix.ReplaceAllString(s, "<key>")
	s = longToken.ReplaceAllStringFunc(s, func(m string) string {
		if strings.ContainsAny(m, "0123456789") && strings.ContainsFunc(m, unicode.IsLetter) {
			return "<key>"
		}
		return m
	})
	return s
}

// replaceKeepingPunctuation replaces each match with placeholder, keeping the
// delimiter before it and the punctuation that ends a sentence or clause
// after it: "open /a/b: denied" becomes "open <path>: denied".
func replaceKeepingPunctuation(re *regexp.Regexp, s, placeholder string) string {
	return re.ReplaceAllStringFunc(s, func(m string) string {
		lead := ""
		if m != "" && strings.ContainsRune(" \t\n(=:,[", rune(m[0])) {
			lead, m = m[:1], m[1:]
		}
		body := strings.TrimRight(m, ":;,.!?")
		return lead + placeholder + m[len(body):]
	})
}
