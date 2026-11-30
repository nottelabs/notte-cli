package cmd

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/config"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

const pageSessionIDTest = "sess_page_123"

func setupPageTest(t *testing.T) *testutil.MockServer {
	t.Helper()
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	t.Cleanup(func() { server.Close() })
	env.SetEnv("NOTTE_API_URL", server.URL())

	origID := sessionID
	sessionID = pageSessionIDTest
	t.Cleanup(func() { sessionID = origID })

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	return server
}

func pageExecResponse() string {
	return `{"action":{"type":"click"},"data":{},"message":"ok","session":{"session_id":"` + pageSessionIDTest + `","status":"ACTIVE"},"success":true}`
}

// Test parseSelector helper
func TestParseSelector(t *testing.T) {
	tests := []struct {
		input        string
		wantID       string
		wantSelector string
		wantErr      bool
	}{
		// Legacy @-prefix format (backwards compatibility)
		{"@B3", "B3", "", false},
		{"@submit-btn", "submit-btn", "", false},

		// New auto-detected ID format (letter + digits)
		{"B1", "B1", "", false},
		{"B3", "B3", "", false},
		{"I5", "I5", "", false},
		{"L10", "L10", "", false},
		{"F2", "F2", "", false},
		{"O3", "O3", "", false},
		{"M1", "M1", "", false},
		{"B999", "B999", "", false},

		// CSS selectors (not IDs)
		{"#btn", "", "#btn", false},
		{".class", "", ".class", false},
		{"button[type=submit]", "", "button[type=submit]", false},
		{"div > span", "", "div > span", false},

		// Edge cases that should be treated as selectors, not IDs
		{"b1", "", "b1", false},                 // lowercase - not an ID
		{"B", "", "B", false},                   // no digits - not an ID
		{"X1", "", "X1", false},                 // invalid letter - not an ID
		{"BB1", "", "BB1", false},               // two letters - not an ID
		{"B1a", "", "B1a", false},               // ends with letter - not an ID
		{"1B", "", "1B", false},                 // starts with digit - not an ID
		{"submit-btn", "", "submit-btn", false}, // contains hyphen - not an ID

		// Error cases
		{"@", "", "", true}, // @ with nothing after
		{"", "", "", true},  // empty string
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			id, selector, err := parseSelector(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("parseSelector(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
				return
			}
			if err != nil {
				return
			}
			if id != tt.wantID {
				t.Errorf("parseSelector(%q) id = %q, want %q", tt.input, id, tt.wantID)
			}
			if selector != tt.wantSelector {
				t.Errorf("parseSelector(%q) selector = %q, want %q", tt.input, selector, tt.wantSelector)
			}
		})
	}
}

// Element Actions Tests

func TestRunPageClick_WithSelector(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageClick(cmd, []string{"#submit-btn"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageClick_WithID(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageClick(cmd, []string{"B3"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageClick_WithIDLegacyPrefix(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageClick(cmd, []string{"@B3"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageClick_WithFlags(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	origTimeout := pageClickTimeout
	origEnter := pageClickEnter
	pageClickTimeout = 5000
	pageClickEnter = true
	t.Cleanup(func() {
		pageClickTimeout = origTimeout
		pageClickEnter = origEnter
	})

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageClick(cmd, []string{"#btn"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageFill(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageFill(cmd, []string{"I1", "hello world"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageFill_WithVaultField(t *testing.T) {
	for _, tc := range []struct{ field, placeholder string }{
		{"email", "user@example.org"},
		{"card_number", "4242 4242 4242 4242"},
		{"card_holder_name", "John Doe"},
		{"card_expiration", "[CardExpirationPlaceholder]"},
		{"card_cvv", "[CardCVVPlaceholder]"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			server := setupPageTest(t)
			path := "/sessions/" + pageSessionIDTest + "/page/execute"
			server.AddResponse(path, 200, pageExecResponse())
			origVaultField := pageFillVaultField
			pageFillVaultField = tc.field
			t.Cleanup(func() { pageFillVaultField = origVaultField })
			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			if err := runPageFill(cmd, []string{"#field"}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			requests := server.Requests(path)
			if len(requests) != 1 {
				t.Fatalf("got %d requests, want 1", len(requests))
			}
			if !strings.Contains(requests[0].Body, `"value":"`+tc.placeholder+`"`) {
				t.Errorf("request must send the placeholder for %s: %s", tc.field, requests[0].Body)
			}
		})
	}
}

func TestRunPageFill_RejectsValueAndVaultField(t *testing.T) {
	origVaultField := pageFillVaultField
	pageFillVaultField = "password"
	t.Cleanup(func() { pageFillVaultField = origVaultField })

	cmd := &cobra.Command{}
	err := runPageFill(cmd, []string{"#password", "literal"})
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("got error %v, want mutually exclusive error", err)
	}
}

func TestRunPageFill_RequiresValueOrVaultField(t *testing.T) {
	origVaultField := pageFillVaultField
	pageFillVaultField = ""
	t.Cleanup(func() { pageFillVaultField = origVaultField })

	cmd := &cobra.Command{}
	err := runPageFill(cmd, []string{"#email"})
	if err == nil || !strings.Contains(err.Error(), "requires a value or --vault-field") {
		t.Fatalf("got error %v, want missing value error", err)
	}
}

func TestRunPageFill_RejectsUnknownVaultField(t *testing.T) {
	origVaultField := pageFillVaultField
	pageFillVaultField = "token"
	t.Cleanup(func() { pageFillVaultField = origVaultField })

	cmd := &cobra.Command{}
	err := runPageFill(cmd, []string{"#token"})
	if err == nil || !strings.Contains(err.Error(), "unsupported vault field") {
		t.Fatalf("got error %v, want unsupported vault field error", err)
	}
}

func TestRunPageFill_WithFlags(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	origClear := pageFillClear
	origEnter := pageFillEnter
	pageFillClear = true
	pageFillEnter = true
	t.Cleanup(func() {
		pageFillClear = origClear
		pageFillEnter = origEnter
	})

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageFill(cmd, []string{"#email", "test@example.com"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageCheck(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageCheck(cmd, []string{"I2"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageSelect(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageSelect(cmd, []string{"#country", "USA"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageDownload(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageDownload(cmd, []string{"L5"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageUpload(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	origFile := pageUploadFile
	pageUploadFile = "/path/to/file.pdf"
	t.Cleanup(func() { pageUploadFile = origFile })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageUpload(cmd, []string{"#file-input"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

// Navigation Actions Tests

func TestRunPageGoto(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageGoto(cmd, []string{"https://example.com"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageNewTab(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageNewTab(cmd, []string{"https://example.com/new"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageBack(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageBack(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageForward(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageForward(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageReload(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageReload(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

// Scroll Actions Tests

func TestRunPageScrollDown(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageScrollDown(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageScrollDown_WithAmount(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageScrollDown(cmd, []string{"500"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageScrollDown_InvalidAmount(t *testing.T) {
	_ = setupPageTest(t)

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runPageScrollDown(cmd, []string{"notanumber"})
	if err == nil {
		t.Fatal("expected error for invalid scroll amount")
	}
	if !strings.Contains(err.Error(), "invalid scroll amount") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunPageScrollUp(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageScrollUp(cmd, []string{"200"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

// Keyboard Actions Tests

func TestRunPagePress(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPagePress(cmd, []string{"Enter"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

// Tab Management Tests

func TestRunPageSwitchTab(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageSwitchTab(cmd, []string{"1"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageSwitchTab_InvalidIndex(t *testing.T) {
	_ = setupPageTest(t)

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runPageSwitchTab(cmd, []string{"abc"})
	if err == nil {
		t.Fatal("expected error for invalid tab index")
	}
	if !strings.Contains(err.Error(), "invalid tab index") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunPageCloseTab(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageCloseTab(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

// Wait/Utility Tests

func TestRunPageWait(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageWait(cmd, []string{"1000"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageWait_InvalidTime(t *testing.T) {
	_ = setupPageTest(t)

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runPageWait(cmd, []string{"invalid"})
	if err == nil {
		t.Fatal("expected error for invalid time value")
	}
	if !strings.Contains(err.Error(), "invalid time value") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Data Extraction Tests

// Page scrape tests removed - now covered by sessions_test.go since page scrape calls runSessionScrape

// Page Observe Tests

func pageObserveResponse() string {
	return `{"metadata":{"url":"https://example.com"},"screenshot":{},"session":{"session_id":"` + pageSessionIDTest + `","status":"ACTIVE"},"space":{"description":"A test page with example content","interaction_actions":[]}}`
}

func TestRunPageObserve(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/observe", 200, pageObserveResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runSessionObserve(cmd, []string{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

// Other Actions Tests

func TestRunPageCaptchaSolve(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageCaptchaSolve(cmd, []string{"recaptcha_v2"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageComplete(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	origSuccess := pageCompleteSuccess
	pageCompleteSuccess = true
	t.Cleanup(func() { pageCompleteSuccess = origSuccess })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageComplete(cmd, []string{"Task completed successfully"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageFormFill(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse("/sessions/"+pageSessionIDTest+"/page/execute", 200, pageExecResponse())

	origData := pageFormFillData
	pageFormFillData = `{"first_name": "John", "email": "john@example.com"}`
	t.Cleanup(func() { pageFormFillData = origData })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runPageFormFill(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunPageFormFill_InvalidKeys(t *testing.T) {
	_ = setupPageTest(t)

	origData := pageFormFillData
	pageFormFillData = `{"name": "John", "favorite_color": "blue"}`
	t.Cleanup(func() { pageFormFillData = origData })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runPageFormFill(cmd, nil)
	if err == nil {
		t.Fatal("expected error for invalid form field keys")
	}
	if !strings.Contains(err.Error(), "invalid FormFillActionKey") {
		t.Fatalf("expected FormFillActionKey validation error, got: %v", err)
	}
	if !strings.Contains(err.Error(), "name") {
		t.Fatalf("expected error to mention invalid key 'name', got: %v", err)
	}
}

func TestRunPageFormFill_InvalidJSON(t *testing.T) {
	_ = setupPageTest(t)

	origData := pageFormFillData
	pageFormFillData = `{invalid json}`
	t.Cleanup(func() { pageFormFillData = origData })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runPageFormFill(cmd, nil)
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	if !strings.Contains(err.Error(), "invalid JSON data") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Test session ID requirement

func TestPageCommand_NoSessionID(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")
	env.SetEnv("NOTTE_SESSION_ID", "")

	server := testutil.NewMockServer()
	t.Cleanup(func() { server.Close() })
	env.SetEnv("NOTTE_API_URL", server.URL())

	// Use isolated config directory so no current_session file is found
	config.SetTestConfigDir(env.TempDir)
	t.Cleanup(func() { config.SetTestConfigDir("") })

	// Clear sessionID
	origID := sessionID
	sessionID = ""
	t.Cleanup(func() { sessionID = origID })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runPageClick(cmd, []string{"#btn"})
	if err == nil {
		t.Fatal("expected error when no session ID available")
	}
	if !strings.Contains(err.Error(), "session ID required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Pointer Actions Tests

const pageExecutePath = "/sessions/" + pageSessionIDTest + "/page/execute"

// setPointerDefaults sets the pointer flag globals to their CLI defaults, since
// the run functions are called directly here rather than through cobra.
func setPointerDefaults(t *testing.T) {
	t.Helper()
	orig := []any{pageMouseClickButton, pageMouseClickCount, pageMouseMoveFromX, pageMouseMoveFromY, pageMouseMoveSteps, pageDragSteps, pageDragButton, pageDragHoldMs}
	pageMouseClickButton, pageMouseClickCount = "left", 1
	pageMouseMoveFromX, pageMouseMoveFromY, pageMouseMoveSteps = 0, 0, 25
	pageDragSteps, pageDragButton, pageDragHoldMs = 25, "left", 0
	t.Cleanup(func() {
		pageMouseClickButton = orig[0].(string)
		pageMouseClickCount = orig[1].(int)
		pageMouseMoveFromX = orig[2].(float64)
		pageMouseMoveFromY = orig[3].(float64)
		pageMouseMoveSteps = orig[4].(int)
		pageDragSteps = orig[5].(int)
		pageDragButton = orig[6].(string)
		pageDragHoldMs = orig[7].(int)
	})
}

// pointerRequestBody runs fn against the mock server and returns the single
// action it sent, decoded.
func pointerRequestBody(t *testing.T, server *testutil.MockServer, fn func() error) map[string]any {
	t.Helper()
	_, _ = testutil.CaptureOutput(func() {
		if err := fn(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	requests := server.Requests(pageExecutePath)
	if len(requests) != 1 {
		t.Fatalf("got %d requests, want 1", len(requests))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(requests[0].Body), &body); err != nil {
		t.Fatalf("request body is not JSON: %v: %s", err, requests[0].Body)
	}
	return body
}

func assertBody(t *testing.T, got, want map[string]any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("request body = %v, want %v", got, want)
	}
}

func newMouseMoveTestCmd() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.Flags().Float64Var(&pageMouseMoveFromX, "from-x", 0, "")
	cmd.Flags().Float64Var(&pageMouseMoveFromY, "from-y", 0, "")
	return cmd
}

func TestRunPageMouseClick(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse(pageExecutePath, 200, pageExecResponse())
	setPointerDefaults(t)

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	body := pointerRequestBody(t, server, func() error { return runPageMouseClick(cmd, []string{"640", "360.5"}) })
	assertBody(t, body, map[string]any{"type": "mouse_click", "x": 640.0, "y": 360.5, "button": "left", "click_count": 1.0})
}

func TestRunPageMouseClick_WithFlags(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse(pageExecutePath, 200, pageExecResponse())
	setPointerDefaults(t)
	pageMouseClickButton, pageMouseClickCount = "right", 2

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	body := pointerRequestBody(t, server, func() error { return runPageMouseClick(cmd, []string{"10", "20"}) })
	assertBody(t, body, map[string]any{"type": "mouse_click", "x": 10.0, "y": 20.0, "button": "right", "click_count": 2.0})
}

func TestRunPageMouseMove(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse(pageExecutePath, 200, pageExecResponse())
	setPointerDefaults(t)

	cmd := newMouseMoveTestCmd()
	body := pointerRequestBody(t, server, func() error { return runPageMouseMove(cmd, []string{"100", "200"}) })
	assertBody(t, body, map[string]any{"type": "mouse_move", "x": 100.0, "y": 200.0, "steps": 25.0})
}

func TestRunPageMouseMove_WithFrom(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse(pageExecutePath, 200, pageExecResponse())
	setPointerDefaults(t)

	cmd := newMouseMoveTestCmd()
	_ = cmd.Flags().Set("from-x", "300")
	_ = cmd.Flags().Set("from-y", "0")
	pageMouseMoveSteps = 40
	body := pointerRequestBody(t, server, func() error { return runPageMouseMove(cmd, []string{"900", "360"}) })
	assertBody(t, body, map[string]any{"type": "mouse_move", "x": 900.0, "y": 360.0, "from_x": 300.0, "from_y": 0.0, "steps": 40.0})
}

func TestRunPageDrag(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse(pageExecutePath, 200, pageExecResponse())
	setPointerDefaults(t)

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	body := pointerRequestBody(t, server, func() error { return runPageDrag(cmd, []string{"200", "400", "900", "400.25"}) })
	assertBody(t, body, map[string]any{
		"type": "mouse_drag", "from_x": 200.0, "from_y": 400.0, "to_x": 900.0, "to_y": 400.25,
		"steps": 25.0, "button": "left", "hold_ms": 0.0,
	})
}

func TestRunPageDrag_WithFlags(t *testing.T) {
	server := setupPageTest(t)
	server.AddResponse(pageExecutePath, 200, pageExecResponse())
	setPointerDefaults(t)
	pageDragSteps, pageDragButton, pageDragHoldMs = 50, "middle", 300

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	body := pointerRequestBody(t, server, func() error { return runPageDrag(cmd, []string{"0", "0", "10", "10"}) })
	assertBody(t, body, map[string]any{
		"type": "mouse_drag", "from_x": 0.0, "from_y": 0.0, "to_x": 10.0, "to_y": 10.0,
		"steps": 50.0, "button": "middle", "hold_ms": 300.0,
	})
}

func TestPageDrag_SwipeAlias(t *testing.T) {
	found, _, err := pageCmd.Find([]string{"swipe"})
	if err != nil {
		t.Fatalf("swipe not found: %v", err)
	}
	if found != pageDragCmd {
		t.Errorf("swipe resolves to %q, want drag", found.Name())
	}
}

func TestPointerCommands_Validation(t *testing.T) {
	tests := []struct {
		name  string
		setup func()
		run   func(cmd *cobra.Command) error
		want  string
	}{
		{"click bad x", nil, func(c *cobra.Command) error { return runPageMouseClick(c, []string{"abc", "1"}) }, "invalid x coordinate"},
		{"click negative y", nil, func(c *cobra.Command) error { return runPageMouseClick(c, []string{"1", "-1"}) }, "must be >= 0"},
		{"click NaN", nil, func(c *cobra.Command) error { return runPageMouseClick(c, []string{"NaN", "1"}) }, "invalid x coordinate"},
		{"click bad button", func() { pageMouseClickButton = "back" }, func(c *cobra.Command) error { return runPageMouseClick(c, []string{"1", "1"}) }, "invalid --button"},
		{"click count 0", func() { pageMouseClickCount = 0 }, func(c *cobra.Command) error { return runPageMouseClick(c, []string{"1", "1"}) }, "invalid --count"},
		{"click count 4", func() { pageMouseClickCount = 4 }, func(c *cobra.Command) error { return runPageMouseClick(c, []string{"1", "1"}) }, "invalid --count"},
		{"move steps 0", func() { pageMouseMoveSteps = 0 }, func(c *cobra.Command) error { return runPageMouseMove(c, []string{"1", "1"}) }, "invalid --steps"},
		{"move from-x only", nil, func(c *cobra.Command) error {
			_ = c.Flags().Set("from-x", "5")
			return runPageMouseMove(c, []string{"1", "1"})
		}, "must be given together"},
		{"move from-x NaN", nil, func(c *cobra.Command) error {
			_ = c.Flags().Set("from-x", "NaN")
			_ = c.Flags().Set("from-y", "5")
			return runPageMouseMove(c, []string{"1", "1"})
		}, "invalid --from-x"},
		{"move from-y infinite", nil, func(c *cobra.Command) error {
			_ = c.Flags().Set("from-x", "5")
			_ = c.Flags().Set("from-y", "+Inf")
			return runPageMouseMove(c, []string{"1", "1"})
		}, "invalid --from-y"},
		{"move from-y negative", nil, func(c *cobra.Command) error {
			_ = c.Flags().Set("from-x", "5")
			_ = c.Flags().Set("from-y", "-1")
			return runPageMouseMove(c, []string{"1", "1"})
		}, "invalid --from-y"},
		{"drag bad to_y", nil, func(c *cobra.Command) error { return runPageDrag(c, []string{"1", "1", "1", "x"}) }, "invalid to_y coordinate"},
		{"drag steps 201", func() { pageDragSteps = 201 }, func(c *cobra.Command) error { return runPageDrag(c, []string{"1", "1", "2", "2"}) }, "invalid --steps"},
		{"drag hold too long", func() { pageDragHoldMs = 5001 }, func(c *cobra.Command) error { return runPageDrag(c, []string{"1", "1", "2", "2"}) }, "invalid --hold-ms"},
		{"drag bad button", func() { pageDragButton = "LEFT" }, func(c *cobra.Command) error { return runPageDrag(c, []string{"1", "1", "2", "2"}) }, "invalid --button"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := setupPageTest(t)
			server.AddResponse(pageExecutePath, 200, pageExecResponse())
			setPointerDefaults(t)
			if tt.setup != nil {
				tt.setup()
			}
			err := tt.run(newMouseMoveTestCmd())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
			if n := len(server.Requests(pageExecutePath)); n != 0 {
				t.Errorf("invalid input sent %d requests, want 0", n)
			}
		})
	}
}
