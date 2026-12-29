package errors

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestParseAPIError_400(t *testing.T) {
	body := []byte(`{
		"error": {
			"code": "INVALID_REQUEST",
			"message": "Invalid session ID format"
		}
	}`)
	resp := &http.Response{
		StatusCode: 400,
	}

	err := ParseAPIError(resp, body)

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}

	if apiErr.StatusCode != 400 {
		t.Errorf("StatusCode = %d, want 400", apiErr.StatusCode)
	}
	if apiErr.Code != "INVALID_REQUEST" {
		t.Errorf("Code = %q, want 'INVALID_REQUEST'", apiErr.Code)
	}
	if apiErr.Message != "Invalid session ID format" {
		t.Errorf("Message = %q, want 'Invalid session ID format'", apiErr.Message)
	}
}

func TestParseAPIError_401(t *testing.T) {
	body := []byte(`{
		"error": {
			"code": "UNAUTHORIZED",
			"message": "Invalid API key"
		}
	}`)
	resp := &http.Response{
		StatusCode: 401,
	}

	err := ParseAPIError(resp, body)

	authErr, ok := err.(*AuthError)
	if !ok {
		t.Fatalf("expected *AuthError, got %T", err)
	}

	if authErr.Reason != "invalid" {
		t.Errorf("Reason = %q, want 'invalid'", authErr.Reason)
	}
	if authErr.Message != "Invalid API key" {
		t.Errorf("Message = %q, want 'Invalid API key'", authErr.Message)
	}
	if authErr.StatusCode != 401 {
		t.Errorf("StatusCode = %d, want 401", authErr.StatusCode)
	}
}

func TestParseAPIError_429(t *testing.T) {
	body := []byte(`{"error": {"code": "RATE_LIMITED"}}`)
	resp := &http.Response{
		StatusCode: 429,
		Header:     http.Header{"Retry-After": []string{"30"}},
	}

	err := ParseAPIError(resp, body)

	rateLimitErr, ok := err.(*RateLimitError)
	if !ok {
		t.Fatalf("expected *RateLimitError, got %T", err)
	}

	if rateLimitErr.RetryAfter.Seconds() != 30 {
		t.Errorf("RetryAfter = %v, want 30s", rateLimitErr.RetryAfter)
	}
}

func TestParseAPIError_429RateLimitDefaultsToOneMinute(t *testing.T) {
	resp := &http.Response{
		StatusCode: 429,
		Header:     http.Header{"X-Error-Class": []string{"NotteApiRateLimitExceededError"}},
	}

	err := ParseAPIError(resp, []byte(`{"detail": "Rate limit exceeded"}`))

	rateLimitErr, ok := err.(*RateLimitError)
	if !ok {
		t.Fatalf("expected *RateLimitError, got %T", err)
	}
	if rateLimitErr.RetryAfter != time.Minute {
		t.Errorf("RetryAfter = %v, want 1m", rateLimitErr.RetryAfter)
	}
	want := "rate limit exceeded: Rate limit exceeded (retry after 1 minute)"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestParseAPIError_429RateLimitUsesRetryAfter(t *testing.T) {
	resp := &http.Response{
		StatusCode: 429,
		Header: http.Header{
			"X-Error-Class": []string{"NotteApiRateLimitExceededError"},
			"Retry-After":   []string{"1"},
		},
	}

	err := ParseAPIError(resp, []byte(`{"detail": "Rate limit exceeded"}`))

	rateLimitErr, ok := err.(*RateLimitError)
	if !ok {
		t.Fatalf("expected *RateLimitError, got %T", err)
	}
	if rateLimitErr.RetryAfter != time.Second {
		t.Errorf("RetryAfter = %v, want 1s", rateLimitErr.RetryAfter)
	}
	want := "rate limit exceeded: Rate limit exceeded (retry after 1 second)"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// "Retry-After: 0" means retry now, not the one-minute default.
func TestParseAPIError_429RateLimitZeroRetryAfter(t *testing.T) {
	resp := &http.Response{
		StatusCode: 429,
		Header: http.Header{
			"X-Error-Class": []string{"NotteApiRateLimitExceededError"},
			"Retry-After":   []string{"0"},
		},
	}

	err := ParseAPIError(resp, []byte(`{"detail": "Rate limit exceeded"}`))

	rateLimitErr, ok := err.(*RateLimitError)
	if !ok {
		t.Fatalf("expected *RateLimitError, got %T", err)
	}
	if rateLimitErr.RetryAfter != 0 {
		t.Errorf("RetryAfter = %v, want 0", rateLimitErr.RetryAfter)
	}
	want := "rate limit exceeded: Rate limit exceeded"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestParseAPIError_429PlanLimit(t *testing.T) {
	msg := "Max active vaults limit exceeded (limit: 1, current: 1). Please close some vaults or upgrade your plan."
	resp := &http.Response{
		StatusCode: 429,
		Header:     http.Header{"X-Error-Class": []string{"NotteApiMaxActiveResourcesError"}},
	}

	err := ParseAPIError(resp, []byte(`{"detail": "`+msg+`"}`))

	planErr, ok := err.(*PlanLimitError)
	if !ok {
		t.Fatalf("expected *PlanLimitError, got %T", err)
	}
	if planErr.StatusCode != 429 {
		t.Errorf("StatusCode = %d, want 429", planErr.StatusCode)
	}
	if got := err.Error(); got != msg {
		t.Errorf("Error() = %q, want the API message as is %q", got, msg)
	}
	if IsRetryable(err) {
		t.Error("a plan limit must not be retryable")
	}
}

func TestParseAPIError_429WorkspaceCapacity(t *testing.T) {
	msg := "Workspace is busy. Wait for active work to finish."
	resp := &http.Response{
		StatusCode: 429,
		Header: http.Header{
			"X-Error-Class": []string{"WorkspaceCapacityError"},
			"Retry-After":   []string{"1"},
		},
	}

	err := ParseAPIError(resp, []byte(`{"detail": "`+msg+`"}`))

	rateLimitErr, ok := err.(*RateLimitError)
	if !ok {
		t.Fatalf("expected *RateLimitError, got %T", err)
	}
	if !rateLimitErr.Capacity || rateLimitErr.RetryAfter != time.Second {
		t.Errorf("got Capacity=%v RetryAfter=%v, want true, 1s", rateLimitErr.Capacity, rateLimitErr.RetryAfter)
	}
	want := msg + " (retry after 1 second)"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if !IsRetryable(err) {
		t.Error("a busy workspace must be retryable")
	}
}

func TestParseAPIError_500(t *testing.T) {
	body := []byte(`{"error": {"message": "Internal server error"}}`)
	resp := &http.Response{
		StatusCode: 500,
	}

	err := ParseAPIError(resp, body)

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}

	if apiErr.StatusCode != 500 {
		t.Errorf("StatusCode = %d, want 500", apiErr.StatusCode)
	}
}

func TestParseAPIError_MalformedJSON(t *testing.T) {
	body := []byte(`not json`)
	resp := &http.Response{
		StatusCode: 500,
	}

	err := ParseAPIError(resp, body)

	// Should still return an APIError with status code
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}

	if apiErr.StatusCode != 500 {
		t.Errorf("StatusCode = %d, want 500", apiErr.StatusCode)
	}
}

// TestParseAPIError_FastAPIDetailString tests that the detail field (string format)
// is parsed correctly for any status code, not just 422
func TestParseAPIError_FastAPIDetailString(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		wantCode   string
	}{
		{"400 Bad Request", 400, "Bad Request"},
		{"404 Not Found", 404, "Not Found"},
		{"422 Unprocessable Entity", 422, "Unprocessable Entity"},
		{"500 Internal Server Error", 500, "Internal Server Error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(`{"detail": "something went wrong"}`)
			resp := &http.Response{
				StatusCode: tt.statusCode,
			}

			err := ParseAPIError(resp, body)

			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("expected *APIError, got %T", err)
			}

			if apiErr.StatusCode != tt.statusCode {
				t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, tt.statusCode)
			}
			if apiErr.Code != tt.wantCode {
				t.Errorf("Code = %q, want %q", apiErr.Code, tt.wantCode)
			}
			if apiErr.Message != "something went wrong" {
				t.Errorf("Message = %q, want 'something went wrong'", apiErr.Message)
			}
		})
	}
}

// TestParseAPIError_FastAPIDetailArray tests that the detail field (array format)
// is parsed correctly for any status code
func TestParseAPIError_FastAPIDetailArray(t *testing.T) {
	body := []byte(`{
		"detail": [
			{"loc": ["body", "url"], "msg": "field required", "type": "value_error.missing"},
			{"loc": ["body", "action"], "msg": "invalid action type", "type": "value_error"}
		]
	}`)
	resp := &http.Response{
		StatusCode: 422,
	}

	err := ParseAPIError(resp, body)

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}

	if apiErr.StatusCode != 422 {
		t.Errorf("StatusCode = %d, want 422", apiErr.StatusCode)
	}
	// Should contain both error messages
	if !strings.Contains(apiErr.Message, "field required") {
		t.Errorf("Message = %q, should contain 'field required'", apiErr.Message)
	}
	if !strings.Contains(apiErr.Message, "invalid action type") {
		t.Errorf("Message = %q, should contain 'invalid action type'", apiErr.Message)
	}
}

func TestParseAPIError_FastAPISingleError(t *testing.T) {
	body := []byte(`{
		"detail": [
			{"loc": ["body"], "msg": "Invalid URL format", "type": "value_error"}
		]
	}`)
	resp := &http.Response{
		StatusCode: 400,
	}

	err := ParseAPIError(resp, body)

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}

	if apiErr.Message != "Invalid URL format" {
		t.Errorf("Message = %q, want 'Invalid URL format'", apiErr.Message)
	}
}

// TestParseAPIError_ErrorAsString tests the case where "error" is a string, not an object
func TestParseAPIError_ErrorAsString(t *testing.T) {
	body := []byte(`{
		"detail": "No snapshot is available",
		"error": "No snapshot is available",
		"message": "No snapshot is available",
		"status": 500
	}`)
	resp := &http.Response{
		StatusCode: 500,
	}

	err := ParseAPIError(resp, body)

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}

	if apiErr.StatusCode != 500 {
		t.Errorf("StatusCode = %d, want 500", apiErr.StatusCode)
	}
	if apiErr.Message != "No snapshot is available" {
		t.Errorf("Message = %q, want 'No snapshot is available'", apiErr.Message)
	}
}

// TestParseAPIError_DetailOverErrorLabel: a short "error" label next to a
// "detail" sentence (the API's answer for a closed session) shows the sentence,
// which says what happened and what to do.
func TestParseAPIError_DetailOverErrorLabel(t *testing.T) {
	body := []byte(`{"error": "Session closed", "detail": "Session 'sess-123' is closed. Please start a new session.", "close_reason": "manual"}`)
	resp := &http.Response{StatusCode: http.StatusGone}

	err := ParseAPIError(resp, body)

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}
	want := "Session 'sess-123' is closed. Please start a new session."
	if apiErr.Message != want {
		t.Errorf("Message = %q, want %q", apiErr.Message, want)
	}
	if apiErr.Code != "Gone" {
		t.Errorf("Code = %q, want Gone", apiErr.Code)
	}
	if got := apiErr.Error(); got != "API error (410): Gone - "+want {
		t.Errorf("Error() = %q", got)
	}
}

// TestParseAPIError_ErrorLabelAlone: an "error" string is still the message
// when the body has nothing else to say.
func TestParseAPIError_ErrorLabelAlone(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"no detail", `{"error": "Something is unavailable"}`},
		{"empty detail", `{"error": "Something is unavailable", "detail": ""}`},
		{"object detail", `{"error": "Something is unavailable", "detail": {"code": 7}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ParseAPIError(&http.Response{StatusCode: http.StatusServiceUnavailable}, []byte(tt.body))
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("expected *APIError, got %T", err)
			}
			if apiErr.Message != "Something is unavailable" {
				t.Errorf("Message = %q, want 'Something is unavailable'", apiErr.Message)
			}
		})
	}
}

// TestParseAPIError_ObjectDetailWithoutLabel keeps the raw detail when it is
// the only thing the body says.
func TestParseAPIError_ObjectDetailWithoutLabel(t *testing.T) {
	err := ParseAPIError(&http.Response{StatusCode: http.StatusBadRequest}, []byte(`{"detail": {"code": 7}}`))
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.Message != `{"code": 7}` {
		t.Errorf("Message = %q, want the raw detail", apiErr.Message)
	}
}

func TestSanitizeMessage(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"short message", "short message"},
		{strings.Repeat("a", 600), strings.Repeat("a", 500) + "..."},
		{"has\x00null\x01bytes", "hasnullbytes"},
		{"keeps\nnewlines", "keeps\nnewlines"},
		{"red\x1b[31m\u009b1mtext\x1b]8;;https://evil.example/\x07", "redtext"},
	}

	for _, tt := range tests {
		got := SanitizeMessage(tt.input)
		if got != tt.want {
			t.Errorf("SanitizeMessage(%q) = %q, want %q", tt.input[:min(20, len(tt.input))], got[:min(20, len(got))], tt.want[:min(20, len(tt.want))])
		}
	}
}

func TestStripTerminalControls(t *testing.T) {
	tests := []struct {
		name, input, want string
	}{
		{"plain text", "hello, world", "hello, world"},
		{"keeps newlines and tabs", "a\tb\nc", "a\tb\nc"},
		{"keeps unicode", "caf\u00e9 \u2603 \u4e2d", "caf\u00e9 \u2603 \u4e2d"},
		{"CSI clear screen and home", "a\x1b[2J\x1b[Hb", "ab"},
		{"CSI colour", "\x1b[1;31mred\x1b[0m", "red"},
		{"CSI private mode", "\x1b[?25lhidden", "hidden"},
		{"OSC title ended by BEL", "\x1b]0;title\x07text", "text"},
		{"OSC 52 clipboard ended by ST", "\x1b]52;c;ZWNobw==\x1b\\text", "text"},
		{"OSC 8 hyperlink", "\x1b]8;;https://evil.example/\x1b\\click\x1b]8;;\x1b\\", "click"},
		{"DCS string", "\x1bPq#0;2;0;0;0\x1b\\text", "text"},
		{"APC string", "\x1b_payload\x1b\\text", "text"},
		{"C1 CSI", "\u009b31mred", "red"},
		{"C1 OSC ended by C1 ST", "\u009d0;title\u009ctext", "text"},
		{"two-character escapes", "\x1b7a\x1bcb\x1bMc", "abc"},
		{"charset selection", "\x1b(0a\x1b(Bb", "ab"},
		{"unterminated OSC keeps its text", "\x1b]not a title", "not a title"},
		{"OSC cut short by another sequence", "\x1b]0;title\x1b[2Jtext\x07", "0;titletext"},
		{"OSC cut short by a newline", "\x1b]8;;https://evil.example/\nlink\x1b\\", "8;;https://evil.example/\nlink"},
		{"lone ESC at end", "text\x1b", "text"},
		{"carriage return, bell, backspace, DEL", "a\rb\x07c\x08d\x7fe", "abcde"},
		{"other C0 and C1", "a\x00b\x0bc\u0085d\u009fe", "abcde"},
		{"right-to-left override", "invoice\u202efdp.exe", "invoicefdp.exe"},
		{"bidi embeddings, overrides and pop", "a\u202ab\u202bc\u202cd\u202de\u202ef", "abcdef"},
		{"bidi isolates", "\u2066admin@notte.cc\u2069 \u2067x\u2068y\u2069", "admin@notte.cc xy"},
		{"bidi marks", "a\u200eb\u200fc\u061cd", "abcd"},
		{"zero-width characters", "co\u200bde\u200c1\u200d2\u20603\ufeff4", "code1234"},
		{"invisible operators", "a\u2061b\u2062c\u2063d\u2064e", "abcde"},
		{"soft hyphen and Mongolian vowel separator", "pay\u00adpal\u180e", "paypal"},
		{"tag characters", "hi\U000E0001\U000E0041\U000E007F", "hi"},
		{"interlinear annotation and Arabic number sign", "a\ufff9b\ufffbc\u0600d", "abcd"},
		{"bidi formatting inside an escape sequence", "\x1b]0;t\u202e\x07text", "text"},
		{"keeps right-to-left letters", "\u05e9\u05dc\u05d5\u05dd \u0645\u0631\u062d\u0628\u0627", "\u05e9\u05dc\u05d5\u05dd \u0645\u0631\u062d\u0628\u0627"},
		{"keeps variation selectors and emoji", "\u2764\ufe0f \U0001F600", "\u2764\ufe0f \U0001F600"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := StripTerminalControls(tt.input); got != tt.want {
				t.Errorf("StripTerminalControls(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestParseAPIError_AdvancedStealthRefusalIsAPlanLimit(t *testing.T) {
	msg := "Advanced Stealth is not enabled for this workspace. Start the session without `advanced_stealth`, or request access."
	resp := &http.Response{
		StatusCode: http.StatusForbidden,
		Header:     http.Header{"X-Error-Class": []string{"AdvancedStealthNotEnabledError"}},
	}

	err := ParseAPIError(resp, []byte(`{"detail": "`+msg+`", "status": 403}`))

	planErr, ok := err.(*PlanLimitError)
	if !ok {
		t.Fatalf("expected *PlanLimitError, got %T: %v", err, err)
	}
	if planErr.StatusCode != http.StatusForbidden {
		t.Errorf("StatusCode = %d, want 403", planErr.StatusCode)
	}
	if got := err.Error(); got != msg {
		t.Errorf("Error() = %q, want the API message as is %q", got, msg)
	}
	if IsRetryable(err) {
		t.Error("a refused Advanced Stealth start must not be retryable")
	}
}

func TestParseAPIError_403WithoutClassIsStillAnAuthError(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}}
	if _, ok := ParseAPIError(resp, []byte(`{"detail": "Forbidden"}`)).(*AuthError); !ok {
		t.Fatal("a 403 without a known class must stay an *AuthError")
	}
}

func TestParseAPIError_OutOfCreditsIsAPlanLimit(t *testing.T) {
	msg := "Free plan limit exceeded: this workspace has no credits left. Buy credits or upgrade your plan to continue."
	// 402 today; 401 from API releases before the status changed.
	for _, status := range []int{402, 401} {
		resp := &http.Response{
			StatusCode: status,
			Header:     http.Header{"X-Error-Class": []string{"NotteApiPlanLimitExceededError"}},
		}

		err := ParseAPIError(resp, []byte(`{"detail": "`+msg+`"}`))

		planErr, ok := err.(*PlanLimitError)
		if !ok {
			t.Fatalf("%d: expected *PlanLimitError, got %T", status, err)
		}
		if planErr.StatusCode != status {
			t.Errorf("StatusCode = %d, want %d", planErr.StatusCode, status)
		}
		if got := err.Error(); got != msg {
			t.Errorf("%d: Error() = %q, want the API message as is %q", status, got, msg)
		}
		if IsRetryable(err) {
			t.Errorf("%d: an out-of-credits refusal must not be retryable", status)
		}
	}
}

func TestParseAPIError_401WithoutClassIsStillAnAuthError(t *testing.T) {
	resp := &http.Response{StatusCode: 401, Header: http.Header{}}
	if _, ok := ParseAPIError(resp, []byte(`{"detail": "Token sk-notte-abcd... is invalid"}`)).(*AuthError); !ok {
		t.Fatal("a rejected key must stay an *AuthError")
	}
}

func TestParseAPIError_429PausedSessionsIsAPlanLimit(t *testing.T) {
	resp := &http.Response{
		StatusCode: 429,
		Header:     http.Header{"X-Error-Class": []string{"PausedSessionsLimitError"}},
	}
	message := "This workspace has reached its plan's limit of 10 paused sessions: resume or stop one before pausing another."
	err := ParseAPIError(resp, []byte(`{"message":"`+message+`"}`))
	if _, ok := err.(*PlanLimitError); !ok || err.Error() != message {
		t.Errorf("got %T %v, want a PlanLimitError with the API's message", err, err)
	}
}
