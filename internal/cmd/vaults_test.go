package cmd

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/output"
	"github.com/nottelabs/notte-cli/internal/testutil"
)

const vaultIDTest = "vault_123"

func setupVaultTest(t *testing.T) *testutil.MockServer {
	t.Helper()
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	t.Cleanup(func() { server.Close() })
	env.SetEnv("NOTTE_API_URL", server.URL())

	origVaultID := vaultID
	vaultID = vaultIDTest
	t.Cleanup(func() { vaultID = origVaultID })

	return server
}

func TestRunVaultsList_Success(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	server.AddResponse("/vaults", 200, `{"items":[{"vault_id":"vault_1","name":"Test Vault","created_at":"2020-01-01T00:00:00Z"}]}`)

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultsList(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunVaultsList_Empty(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	server.AddResponse("/vaults", 200, `{"items":[]}`)

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultsList(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "No vaults (◡︵◡)") {
		t.Errorf("expected empty message, got %q", stdout)
	}
}

func TestRunVaultsCreate_Success(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	server.AddResponse("/vaults/create", 200, `{"vault_id":"vault_1","name":"Test Vault","created_at":"2020-01-01T00:00:00Z"}`)

	origName := VaultCreateName
	t.Cleanup(func() { VaultCreateName = origName })
	VaultCreateName = "Test Vault"

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultsCreate(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

// A plan limit is a 429, but waiting does not lift it: it must keep the API's
// message, give no retry time and not exit as rate limited.
func TestRunVaultsCreate_PlanLimit(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	msg := "Max active vaults limit exceeded (limit: 1, current: 1). Please close some vaults or upgrade your plan."
	server.AddResponseWithHeaders("/vaults/create", 429, `{"detail": "`+msg+`"}`,
		map[string]string{"X-Error-Class": "NotteApiMaxActiveResourcesError"})

	origName := VaultCreateName
	t.Cleanup(func() { VaultCreateName = origName })
	VaultCreateName = "Test Vault"

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	var err error
	_, _ = testutil.CaptureOutput(func() { err = runVaultsCreate(cmd, nil) })
	if err == nil || err.Error() != msg {
		t.Fatalf("error %v, want the API message %q", err, msg)
	}
	code, exit := classifyError(err)
	if code != "plan_limit" || exit != ExitFailure {
		t.Errorf("got (%q, %d), want (plan_limit, %d)", code, exit, ExitFailure)
	}

	formatter := &output.JSONFormatter{ErrorCode: code}
	_, stderr := testutil.CaptureOutput(func() { formatter.PrintError(err) })
	var printed map[string]string
	if jsonErr := json.Unmarshal([]byte(stderr), &printed); jsonErr != nil {
		t.Fatalf("stderr %q is not one JSON object: %v", stderr, jsonErr)
	}
	if printed["code"] != "plan_limit" || printed["error"] != msg {
		t.Errorf("printed %v", printed)
	}
}

func TestRunVaultsCreate_NoName(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")

	server := testutil.NewMockServer()
	defer server.Close()
	env.SetEnv("NOTTE_API_URL", server.URL())

	server.AddResponse("/vaults/create", 200, `{"vault_id":"vault_2","name":"","created_at":"2020-01-01T00:00:00Z"}`)

	origName := VaultCreateName
	t.Cleanup(func() { VaultCreateName = origName })
	VaultCreateName = ""

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultsCreate(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunVaultUpdate(t *testing.T) {
	server := setupVaultTest(t)
	server.AddResponse("/vaults/"+vaultIDTest, 200, `{"vault_id":"`+vaultIDTest+`","name":"Vault","created_at":"2020-01-01T00:00:00Z"}`)

	origName := VaultUpdateName
	VaultUpdateName = "New Name"
	t.Cleanup(func() { VaultUpdateName = origName })

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultUpdate(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunVaultDelete(t *testing.T) {
	server := setupVaultTest(t)
	server.AddResponse("/vaults/"+vaultIDTest, 200, `{"status":"deleted","message":"deleted"}`)

	SetSkipConfirmation(true)
	t.Cleanup(func() { SetSkipConfirmation(false) })

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultDelete(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "Deleted ") {
		t.Errorf("expected delete message, got %q", stdout)
	}
}

func TestRunVaultDeleteCancelled(t *testing.T) {
	_ = setupVaultTest(t)

	origSkip := skipConfirmation
	t.Cleanup(func() { skipConfirmation = origSkip })
	skipConfirmation = false

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	_, _ = w.WriteString("n\n")
	_ = w.Close()

	// The answer comes through a pipe, as a front end relaying typed input does.
	t.Setenv("NOTTE_FORCE_INTERACTIVE", "1")
	origStdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = origStdin
		_ = r.Close()
	})

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultDelete(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "Cancelled.") {
		t.Errorf("expected cancel message, got %q", stdout)
	}
}

func TestRunVaultCredentialsList(t *testing.T) {
	server := setupVaultTest(t)
	server.AddResponse("/vaults/"+vaultIDTest, 200, `{"credentials":[{"url":"https://example.com","email":"test@example.com"}]}`)

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultCredentialsList(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunVaultCredentialsList_Empty(t *testing.T) {
	server := setupVaultTest(t)
	server.AddResponse("/vaults/"+vaultIDTest, 200, `{"credentials":[]}`)

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultCredentialsList(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "No credentials (◡︵◡)") {
		t.Errorf("expected empty message, got %q", stdout)
	}
}

func TestRunVaultCredentialsAdd(t *testing.T) {
	server := setupVaultTest(t)
	server.AddResponse("/vaults/"+vaultIDTest+"/credentials", 200, `{"status":"ok"}`)

	origURL := VaultCredentialsAddUrl
	origEmail := VaultCredentialsAddCredentialsEmail
	origUser := VaultCredentialsAddCredentialsUsername
	origPass := VaultCredentialsAddCredentialsPassword
	origMFA := VaultCredentialsAddCredentialsMfaSecret
	t.Cleanup(func() {
		VaultCredentialsAddUrl = origURL
		VaultCredentialsAddCredentialsEmail = origEmail
		VaultCredentialsAddCredentialsUsername = origUser
		VaultCredentialsAddCredentialsPassword = origPass
		VaultCredentialsAddCredentialsMfaSecret = origMFA
	})

	VaultCredentialsAddUrl = "https://example.com"
	VaultCredentialsAddCredentialsEmail = "test@example.com"
	VaultCredentialsAddCredentialsUsername = "user"
	VaultCredentialsAddCredentialsPassword = "pass"
	VaultCredentialsAddCredentialsMfaSecret = "mfa"

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultCredentialsAdd(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunVaultCredentialsAdd_InvalidURL(t *testing.T) {
	_ = setupVaultTest(t)

	origURL := VaultCredentialsAddUrl
	origEmail := VaultCredentialsAddCredentialsEmail
	origUser := VaultCredentialsAddCredentialsUsername
	origPass := VaultCredentialsAddCredentialsPassword
	origMFA := VaultCredentialsAddCredentialsMfaSecret
	t.Cleanup(func() {
		VaultCredentialsAddUrl = origURL
		VaultCredentialsAddCredentialsEmail = origEmail
		VaultCredentialsAddCredentialsUsername = origUser
		VaultCredentialsAddCredentialsPassword = origPass
		VaultCredentialsAddCredentialsMfaSecret = origMFA
	})

	VaultCredentialsAddUrl = "://bad"
	VaultCredentialsAddCredentialsPassword = "pass"

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runVaultCredentialsAdd(cmd, nil)
	if err == nil {
		t.Fatal("expected error for invalid URL")
	}
	if !strings.Contains(err.Error(), "invalid URL format") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunVaultCredentialsAdd_EmptyPassword(t *testing.T) {
	_ = setupVaultTest(t)

	origURL := VaultCredentialsAddUrl
	origPass := VaultCredentialsAddCredentialsPassword
	t.Cleanup(func() {
		VaultCredentialsAddUrl = origURL
		VaultCredentialsAddCredentialsPassword = origPass
	})

	VaultCredentialsAddUrl = "https://example.com"
	VaultCredentialsAddCredentialsPassword = "   "

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runVaultCredentialsAdd(cmd, nil)
	if err == nil {
		t.Fatal("expected error for empty password")
	}
	if !strings.Contains(err.Error(), "password cannot be empty") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunVaultCredentialsAdd_InvalidEmail(t *testing.T) {
	_ = setupVaultTest(t)

	origURL := VaultCredentialsAddUrl
	origEmail := VaultCredentialsAddCredentialsEmail
	origPass := VaultCredentialsAddCredentialsPassword
	t.Cleanup(func() {
		VaultCredentialsAddUrl = origURL
		VaultCredentialsAddCredentialsEmail = origEmail
		VaultCredentialsAddCredentialsPassword = origPass
	})

	VaultCredentialsAddUrl = "https://example.com"
	VaultCredentialsAddCredentialsEmail = "not-an-email"
	VaultCredentialsAddCredentialsPassword = "pass"

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runVaultCredentialsAdd(cmd, nil)
	if err == nil {
		t.Fatal("expected error for invalid email")
	}
	if !strings.Contains(err.Error(), "invalid email format") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunVaultCredentialsGet(t *testing.T) {
	server := setupVaultTest(t)
	server.AddResponse("/vaults/"+vaultIDTest+"/credentials", 200, `{"credentials":{"password":"pass","email":"test@example.com"}}`)

	origURL := vaultCredentialsGetURL
	vaultCredentialsGetURL = "https://example.com"
	t.Cleanup(func() { vaultCredentialsGetURL = origURL })

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultCredentialsGet(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if stdout == "" {
		t.Error("expected output, got empty string")
	}
}

func TestRunVaultCredentialsDelete(t *testing.T) {
	server := setupVaultTest(t)
	server.AddResponse("/vaults/"+vaultIDTest+"/credentials", 200, `{"status":"deleted","message":"deleted"}`)

	origURL := vaultCredentialsDeleteURL
	vaultCredentialsDeleteURL = "https://example.com"
	t.Cleanup(func() { vaultCredentialsDeleteURL = origURL })

	SetSkipConfirmation(true)
	t.Cleanup(func() { SetSkipConfirmation(false) })

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultCredentialsDelete(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "Deleted ") {
		t.Errorf("expected delete message, got %q", stdout)
	}
}

func TestRunVaultCredentialsDeleteCancelled(t *testing.T) {
	_ = setupVaultTest(t)

	origURL := vaultCredentialsDeleteURL
	vaultCredentialsDeleteURL = "https://example.com"
	t.Cleanup(func() { vaultCredentialsDeleteURL = origURL })

	origSkip := skipConfirmation
	t.Cleanup(func() { skipConfirmation = origSkip })
	skipConfirmation = false

	origFormat := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = origFormat })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	_, _ = w.WriteString("n\n")
	_ = w.Close()

	// The answer comes through a pipe, as a front end relaying typed input does.
	t.Setenv("NOTTE_FORCE_INTERACTIVE", "1")
	origStdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = origStdin
		_ = r.Close()
	})

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		err := runVaultCredentialsDelete(cmd, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "Cancelled.") {
		t.Errorf("expected cancel message, got %q", stdout)
	}
}
