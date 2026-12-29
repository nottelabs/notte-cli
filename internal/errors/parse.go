package errors

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// apiErrorResponse represents the JSON error format from the API
// Supports multiple formats:
// - Nested: {"error": {"code": "...", "message": "..."}}
// - Flat error string: {"error": "..."}
// - Flat message: {"message": "..."}
// - FastAPI detail string: {"detail": "..."}
// - FastAPI detail array: {"detail": [{"loc": [...], "msg": "...", "type": "..."}]}
type apiErrorResponse struct {
	// Error can be a string or an object, so use RawMessage
	Error json.RawMessage `json:"error,omitempty"`
	// Flat error format
	Message    string `json:"message"`
	StatusCode int    `json:"status_code"`
	// FastAPI validation error format (can be string or array)
	Detail json.RawMessage `json:"detail,omitempty"`
}

// nestedError represents the nested error object format
type nestedError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Source  string `json:"source,omitempty"`
}

// fastAPIValidationError represents a single validation error from FastAPI
type fastAPIValidationError struct {
	Loc  []any  `json:"loc"`
	Msg  string `json:"msg"`
	Type string `json:"type"`
}

// ParseAPIError parses an HTTP response into an appropriate error type.
// The body parameter should contain the already-read response body bytes
// (from the generated client's resp.Body field).
func ParseAPIError(resp *http.Response, body []byte) error {
	if resp == nil {
		return &APIError{Message: "nil response"}
	}

	// Handle rate limiting and plan limits separately
	if resp.StatusCode == http.StatusTooManyRequests {
		return parseTooManyRequests(resp, body)
	}

	// Try to parse JSON error body for all error responses
	var apiResp apiErrorResponse
	var message string
	if err := json.Unmarshal(body, &apiResp); err == nil {
		message = extractErrorMessage(&apiResp)
	}

	// If JSON parsing failed, use raw body as message
	if message == "" && len(body) > 0 {
		message = string(body)
	}

	// An exhausted credit balance (402, or 401 from older API releases) is
	// not a key problem: report it as a plan limit with the API's message.
	if resp.Header.Get(errorClassHeader) == errorClassPlanLimitExceeded {
		return &PlanLimitError{Message: SanitizeMessage(message), StatusCode: resp.StatusCode}
	}

	// A workspace refused Advanced Stealth is not a key problem: the API's
	// message names the flag and how to proceed, so report it as a plan limit.
	if resp.StatusCode == http.StatusForbidden && resp.Header.Get(errorClassHeader) == errorClassAdvancedStealth {
		return &PlanLimitError{Message: SanitizeMessage(message), StatusCode: resp.StatusCode}
	}

	// Handle auth-specific status codes with detailed messages
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return &AuthError{
			Reason:     "invalid",
			Message:    SanitizeMessage(message),
			StatusCode: resp.StatusCode,
		}
	case http.StatusForbidden:
		return &AuthError{
			Reason:     "forbidden",
			Message:    SanitizeMessage(message),
			StatusCode: resp.StatusCode,
		}
	}

	// Parse the error field for other errors (can be string or object)
	var code, source string
	if len(apiResp.Error) > 0 {
		// Try as nested object first
		var nested nestedError
		if err := json.Unmarshal(apiResp.Error, &nested); err == nil {
			code = nested.Code
			source = nested.Source
		}
	}

	if code == "" {
		code = http.StatusText(resp.StatusCode)
	}

	return &APIError{
		StatusCode: resp.StatusCode,
		Code:       code,
		Message:    SanitizeMessage(message),
		Source:     source,
	}
}

// extractErrorMessage extracts the error message from various API response formats
func extractErrorMessage(apiResp *apiErrorResponse) string {
	var message string
	// A string "error" is often a short label ("Session closed") next to a
	// sentence in "detail" that says what happened and what to do: it is used
	// only when the body has no other message.
	var label string

	// Try parsing the error field (can be string or object)
	if len(apiResp.Error) > 0 {
		// Try as nested object first
		var nested nestedError
		if err := json.Unmarshal(apiResp.Error, &nested); err == nil {
			message = nested.Message
		} else {
			// Try as string
			var errStr string
			if err := json.Unmarshal(apiResp.Error, &errStr); err == nil {
				label = errStr
			}
		}
	}

	// Fall back to flat message field
	if message == "" {
		message = apiResp.Message
	}

	// Fall back to detail field
	if message == "" {
		message, _ = parseDetailText(apiResp.Detail)
	}

	if message == "" {
		message = label
	}

	if message == "" {
		message = parseDetailMessage(apiResp.Detail)
	}

	return message
}

// parseDetailMessage extracts a message from FastAPI's detail field
// which can be either a string or an array of validation errors
func parseDetailMessage(detail json.RawMessage) string {
	if text, ok := parseDetailText(detail); ok {
		return text
	}

	// Fallback: return the raw detail as string
	return string(detail)
}

// parseDetailText is the text of a detail field that is a string or an array
// of validation errors ("" when there is none); ok is false for any other
// shape, such as an object.
func parseDetailText(detail json.RawMessage) (text string, ok bool) {
	if len(detail) == 0 {
		return "", true
	}

	// Try parsing as a simple string first
	var detailStr string
	if err := json.Unmarshal(detail, &detailStr); err == nil {
		return detailStr, true
	}

	// Try parsing as an array of validation errors
	var validationErrors []fastAPIValidationError
	if err := json.Unmarshal(detail, &validationErrors); err == nil && len(validationErrors) > 0 {
		// Combine all error messages
		var messages []string
		for _, ve := range validationErrors {
			if ve.Msg != "" {
				messages = append(messages, ve.Msg)
			}
		}
		return strings.Join(messages, "; "), true
	}

	return "", false
}

// The API names the class of a 429 in the X-Error-Class header.
const (
	errorClassHeader            = "X-Error-Class"
	errorClassMaxActiveResource = "NotteApiMaxActiveResourcesError"
	errorClassPausedSessions    = "PausedSessionsLimitError"
	errorClassWorkspaceCapacity = "WorkspaceCapacityError"
	errorClassAdvancedStealth   = "AdvancedStealthNotEnabledError"
	errorClassPlanLimitExceeded = "NotteApiPlanLimitExceededError"
)

// parseTooManyRequests tells a plan limit, which no retry fixes, from a
// workspace busy with other work and from a genuine rate limit.
func parseTooManyRequests(resp *http.Response, body []byte) error {
	message := SanitizeMessage(rawErrorMessage(body))

	// hasRetryAfter tells "Retry-After: 0" apart from a missing or unreadable
	// header: only the latter gets the default wait below.
	var retryAfter time.Duration
	hasRetryAfter := false
	if header := resp.Header.Get("Retry-After"); header != "" {
		if seconds, err := strconv.Atoi(header); err == nil && seconds >= 0 {
			retryAfter = time.Duration(seconds) * time.Second
			hasRetryAfter = true
		}
	}

	switch resp.Header.Get(errorClassHeader) {
	case errorClassMaxActiveResource, errorClassPausedSessions:
		return &PlanLimitError{Message: message, StatusCode: resp.StatusCode}
	case errorClassWorkspaceCapacity:
		return &RateLimitError{RetryAfter: retryAfter, Message: message, Capacity: true}
	}

	if !hasRetryAfter {
		retryAfter = 60 * time.Second // Default for a rate limit without Retry-After
	}
	return &RateLimitError{RetryAfter: retryAfter, Message: message}
}

// rawErrorMessage reads the message of an error body, or the body itself when
// it is not one of the API's JSON error shapes.
func rawErrorMessage(body []byte) string {
	var message string
	var apiResp apiErrorResponse
	if err := json.Unmarshal(body, &apiResp); err == nil {
		message = extractErrorMessage(&apiResp)
	}
	if message == "" && len(body) > 0 {
		message = string(body)
	}
	return message
}

// SanitizeMessage cleans error messages for safe display
func SanitizeMessage(msg string) string {
	const maxLen = 500

	// Truncate if too long
	if len(msg) > maxLen {
		msg = msg[:maxLen] + "..."
	}

	return StripTerminalControls(msg)
}

// StripTerminalControls removes from text the server sent (error messages,
// search answers, scraped pages) everything a terminal would act on instead of
// display: escape sequences in their 7-bit (ESC-introduced) and 8-bit (C1)
// forms, including OSC strings such as titles, hyperlinks and clipboard writes,
// and every other C0 or C1 control character and DEL. Newlines and tabs stay.
// An OSC or DCS string that reaches another control character before its
// terminator loses only its introducer, so the rest of the text stays visible.
//
// It also removes the Unicode format characters (category Cf), which change how
// the text reads without being seen: bidirectional embeddings, overrides,
// isolates and marks reorder the characters around them, and zero-width
// spaces and joiners, the word joiner, the byte order mark, the soft hyphen
// and the tag characters are invisible. Download names refuse the same set
// (checkDownloadName).
func StripTerminalControls(s string) string {
	rs := []rune(s)
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if IsDisplayed(r) {
			sb.WriteRune(r)
			continue
		}
		intro, next := r, i+1
		if r == 0x1b && next < len(rs) {
			switch c := rs[next]; {
			case c >= 0x40 && c <= 0x5f:
				// ESC [, ESC ], ... are the 7-bit forms of the C1 controls.
				intro, next = c+0x40, next+1
			case c >= 0x20 && c <= 0x2f:
				// Intermediate bytes, then a final byte (charset selection).
				for next < len(rs) && rs[next] >= 0x20 && rs[next] <= 0x2f {
					next++
				}
				if next < len(rs) && rs[next] >= 0x30 && rs[next] <= 0x7e {
					next++
				}
			case c >= 0x30 && c <= 0x7e:
				// Two-character escapes such as ESC 7 or ESC c.
				next++
			}
		}
		switch intro {
		case 0x9b: // CSI: parameter and intermediate bytes, then a final byte
			for next < len(rs) && rs[next] >= 0x20 && rs[next] <= 0x3f {
				next++
			}
			if next < len(rs) && rs[next] >= 0x40 && rs[next] <= 0x7e {
				next++
			}
		case 0x90, 0x98, 0x9d, 0x9e, 0x9f: // DCS, SOS, OSC, PM, APC: a string up to BEL or ST
			if end := stringTerminatorEnd(rs, next); end > 0 {
				next = end
			}
		}
		i = next - 1
	}
	return sb.String()
}

// IsDisplayed reports whether a terminal shows r as it is: a newline, a tab, or
// a printable character that is neither a C1 control, DEL nor a Unicode format
// character.
func IsDisplayed(r rune) bool {
	if r == '\n' || r == '\t' {
		return true
	}
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return false
	}
	return r < 0xad || !unicode.Is(unicode.Cf, r)
}

// stringTerminatorEnd returns the index just past the BEL or ST (ESC \ or C1
// ST) that ends a control string starting at from, or -1 if the text ends or
// another control character comes first. Stopping there keeps the whole strip
// one pass over the text.
func stringTerminatorEnd(rs []rune, from int) int {
	for j := from; j < len(rs); j++ {
		r := rs[j]
		switch {
		case r == 0x07 || r == 0x9c:
			return j + 1
		case r == 0x1b && j+1 < len(rs) && rs[j+1] == '\\':
			return j + 2
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			return -1
		}
	}
	return -1
}
