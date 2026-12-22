//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// validFunctionContent returns valid Python function code for testing
// Must contain a notte session to pass API validation
func validFunctionContent() string {
	return "def run(test: str = 'test'):\n\tprint(f'Hello, World! {test}')\n\tnotte.Session()\n"
}

// createTempFunctionFile creates a temporary file with valid function content
func createTempFunctionFile(t *testing.T) string {
	t.Helper()
	tmpFile, err := os.CreateTemp("", "test-function-*.py")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	if _, err := tmpFile.WriteString(validFunctionContent()); err != nil {
		t.Fatalf("Failed to write function file: %v", err)
	}
	tmpFile.Close()
	t.Cleanup(func() { os.Remove(tmpFile.Name()) })
	return tmpFile.Name()
}

func TestFunctionsList(t *testing.T) {
	// List functions - this should always work, even if empty
	result := runCLI(t, "functions", "list")
	requireSuccess(t, result)
	t.Log("Successfully listed functions")

	// The API may return either a paginated response or an array directly
	// Try to parse as array first (common case)
	var items []struct {
		FunctionID    string `json:"function_id"`
		LatestVersion string `json:"latest_version"`
		Status        string `json:"status"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &items); err != nil {
		// Try paginated response format
		var listResp struct {
			Items []struct {
				FunctionID    string `json:"function_id"`
				LatestVersion string `json:"latest_version"`
				Status        string `json:"status"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(result.Stdout), &listResp); err != nil {
			t.Fatalf("Failed to parse list response: %v", err)
		}
		items = listResp.Items
	}
	t.Logf("Found %d functions", len(items))
}

func TestFunctionsCreateThenDelete(t *testing.T) {
	// Create a function and immediately delete it
	tmpFile := createTempFunctionFile(t)

	// Create function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "test-create-delete", "--description", "Integration test function")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID    string   `json:"function_id"`
		LatestVersion string   `json:"latest_version"`
		Status        string   `json:"status"`
		Name          string   `json:"name"`
		Description   string   `json:"description"`
		Versions      []string `json:"versions"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}

	functionID := createResp.FunctionID
	if functionID == "" {
		t.Fatal("No function ID returned from create command")
	}
	defer cleanupFunction(t, functionID)

	// Validate create response
	if createResp.Status != "active" {
		t.Errorf("Expected status 'active', got %q", createResp.Status)
	}
	if createResp.Name != "test-create-delete" {
		t.Errorf("Expected name 'test-create-delete', got %q", createResp.Name)
	}
	if createResp.Description != "Integration test function" {
		t.Errorf("Expected description 'Integration test function', got %q", createResp.Description)
	}
	if createResp.LatestVersion == "" {
		t.Error("Expected latest_version to be set")
	}
	if len(createResp.Versions) == 0 {
		t.Error("Expected versions to be non-empty")
	}
	t.Logf("Created function: %s (version: %s)", functionID, createResp.LatestVersion)

	t.Log("Function create then delete test completed successfully")
}

func TestFunctionsDownloadVersion(t *testing.T) {
	tmpFile := createTempFunctionFile(t)
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "download-integration-test")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID    string `json:"function_id"`
		LatestVersion string `json:"latest_version"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	if createResp.FunctionID == "" || createResp.LatestVersion == "" {
		t.Fatalf("Create response is missing function ID or version: %+v", createResp)
	}
	defer cleanupFunction(t, createResp.FunctionID)

	outputPath := filepath.Join(t.TempDir(), "downloaded-function.py")
	result = runCLI(t, "functions", "download", outputPath,
		"--function-id", createResp.FunctionID,
		"--version", createResp.LatestVersion)
	requireSuccess(t, result)

	downloaded, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("Failed to read downloaded function: %v", err)
	}
	original, err := os.ReadFile(tmpFile)
	if err != nil {
		t.Fatalf("Failed to read original function: %v", err)
	}
	if !bytes.Equal(downloaded, original) {
		t.Fatalf("Downloaded function does not match uploaded function\nwant: %q\ngot:  %q", original, downloaded)
	}
}

// A failed download of the function's code names the object without the
// presigned URL's query, whose signature would let anyone who reads the error
// fetch the code. The download goes through a proxy that refuses connections,
// while API calls bypass it, so the storage request fails as on a broken network.
func TestFunctionsDownloadErrorOmitsThePresignedQuery(t *testing.T) {
	tmpFile := createTempFunctionFile(t)
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "download-error-integration-test")
	requireSuccess(t, result)
	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil || createResp.FunctionID == "" {
		t.Fatalf("Failed to parse create response: %v: %s", err, result.Stdout)
	}
	defer cleanupFunction(t, createResp.FunctionID)

	result = runCLIWithEnv(t, storageUnreachableEnv(t),
		"functions", "download", filepath.Join(t.TempDir(), "code.py"), "--function-id", createResp.FunctionID)
	requireFailure(t, result)
	output := result.Stdout + result.Stderr
	if !strings.Contains(output, "failed to download function") || !strings.Contains(output, createResp.FunctionID) {
		t.Fatalf("Expected the download error to name the function's code object, got: %s", output)
	}
	requireNoPresignedQuery(t, output)
}

// storageUnreachableEnv sends HTTPS requests through a proxy that refuses
// connections, except to the API, so the CLI reaches the API but every
// presigned storage download fails as on a broken network.
func storageUnreachableEnv(t *testing.T) map[string]string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadProxy := "http://" + listener.Addr().String()
	_ = listener.Close()
	apiURL := os.Getenv("NOTTE_API_URL")
	if apiURL == "" {
		apiURL = "https://api.notte.cc"
	}
	api, err := url.Parse(apiURL)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"HTTPS_PROXY": deadProxy, "https_proxy": deadProxy,
		"NO_PROXY": api.Hostname(), "no_proxy": api.Hostname(),
	}
}

// requireNoPresignedQuery fails when output holds a presigned URL's query.
func requireNoPresignedQuery(t *testing.T, output string) {
	t.Helper()
	for _, query := range []string{"X-Amz-Signature", "X-Amz-Credential", "X-Amz-Security-Token", "Signature="} {
		if strings.Contains(output, query) {
			t.Fatalf("The download error holds the presigned query (%s)", query)
		}
	}
}

func TestFunctionSecretsLifecycle(t *testing.T) {
	secretName := "INTEGRATION_SECRET_" + strings.NewReplacer("-", "_", ":", "_", ".", "_").Replace(time.Now().UTC().Format(time.RFC3339Nano))
	secretValue := "integration-secret-value"

	result := runCLI(t, "function", "secrets", "set", secretName, secretValue)
	requireSuccess(t, result)

	var setResp struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &setResp); err != nil {
		t.Fatalf("Failed to parse secret set response: %v", err)
	}
	if setResp.ID == "" {
		t.Fatal("No secret ID returned from set command")
	}
	if setResp.Name != secretName {
		t.Errorf("Expected secret name %q, got %q", secretName, setResp.Name)
	}
	if setResp.Namespace != "function_env" {
		t.Errorf("Expected namespace function_env, got %q", setResp.Namespace)
	}
	deleted := false
	defer func() {
		if !deleted {
			result := runCLI(t, "function", "secrets", "delete", setResp.ID)
			if result.ExitCode != 0 {
				t.Logf("Warning: failed to cleanup function secret %s: %s", setResp.ID, result.Stderr)
			}
		}
	}()

	result = runCLI(t, "function", "secrets", "get", secretName)
	requireSuccess(t, result)
	var getResp struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &getResp); err != nil {
		t.Fatalf("Failed to parse secret get response: %v", err)
	}
	if getResp.Value != secretValue {
		t.Errorf("Expected secret value %q, got %q", secretValue, getResp.Value)
	}

	result = runCLI(t, "function", "secrets", "list")
	requireSuccess(t, result)
	if !containsString(result.Stdout, secretName) {
		t.Errorf("Function secrets list did not contain %q", secretName)
	}

	result = runCLI(t, "function", "secrets", "delete", setResp.ID)
	requireSuccess(t, result)
	deleted = true
	t.Log("Function secrets lifecycle test completed successfully")
}

func TestFunctionsLifecycle(t *testing.T) {
	tmpFile := createTempFunctionFile(t)

	// Step 1: Create a new function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "lifecycle-test-function")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse function create response: %v", err)
	}
	functionID := createResp.FunctionID
	if functionID == "" {
		t.Fatal("No function ID returned from create command")
	}
	t.Logf("Created function: %s", functionID)
	defer cleanupFunction(t, functionID)

	// Step 2: Show function details
	result = runCLI(t, "functions", "show", "--function-id", functionID)
	requireSuccess(t, result)
	if !containsString(result.Stdout, functionID) {
		t.Error("Function show did not contain function ID")
	}
	t.Log("Successfully retrieved function details")

	// Step 3: List functions - should include our function
	result = runCLI(t, "functions", "list")
	requireSuccess(t, result)
	if !containsString(result.Stdout, functionID) {
		t.Error("Function list did not contain our function")
	}
	t.Log("Function appears in list")

	// Step 4: Update function with new code
	result = runCLI(t, "functions", "update", "--function-id", functionID, "--file", tmpFile)
	requireSuccess(t, result)
	t.Log("Successfully updated function")

	// Step 5: List function runs (should be empty initially)
	result = runCLI(t, "functions", "runs", "--function-id", functionID)
	requireSuccess(t, result)
	t.Log("Function lifecycle test completed successfully")
}

func TestFunctionIDResolution(t *testing.T) {
	// This test verifies the function ID resolution feature:
	// 1. Create a function and verify current_function file is created
	// 2. Run subsequent commands without --function-id and verify they use the saved function
	// 3. Delete the function and verify current_function file is cleared

	tmpFile := createTempFunctionFile(t)

	// Step 1: Create a new function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "id-resolution-test")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse function create response: %v", err)
	}
	functionID := createResp.FunctionID
	if functionID == "" {
		t.Fatal("No function ID returned from create command")
	}
	t.Logf("Created function: %s", functionID)

	// Track whether the function was already deleted (by the test logic)
	deleted := false
	defer func() {
		if !deleted {
			cleanupFunction(t, functionID)
		}
	}()

	// Step 2: Verify current_function file was created
	homeDir, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("Failed to get home dir: %v", err)
	}
	currentFunctionFile := filepath.Join(homeDir, ".notte", "cli", "current_function")
	data, err := os.ReadFile(currentFunctionFile)
	if err != nil {
		t.Fatalf("Failed to read current_function file: %v", err)
	}
	if string(data) != functionID {
		t.Errorf("current_function file contains %q, expected %q", string(data), functionID)
	}
	t.Log("Verified current_function file was created with correct function ID")

	// Step 3: Test show command without --function-id should use the saved function
	result = runCLI(t, "functions", "show")
	requireSuccess(t, result)
	if !containsString(result.Stdout, functionID) {
		t.Error("Function show without --function-id did not return the current function")
	}
	t.Log("Successfully used current function for 'show' command")

	// Step 4: Test runs command without --function-id should use the saved function
	result = runCLI(t, "functions", "runs")
	requireSuccess(t, result)
	t.Log("Successfully used current function for 'runs' command")

	// Step 4a: Test run command without --function-id should use the saved function
	result = runCLI(t, "functions", "run")
	requireSuccess(t, result)
	if !containsString(result.Stdout, functionID) {
		t.Error("Function run without --function-id did not use the current function")
	}
	t.Log("Successfully used current function for 'run' command")

	// Step 5: Test delete command without --function-id should use the saved function and clear it
	result = runCLI(t, "functions", "delete")
	requireSuccess(t, result)
	deleted = true // Mark as deleted so deferred cleanup is skipped
	t.Log("Successfully deleted current function")

	// Step 6: Verify current_function file was cleared
	if _, err := os.Stat(currentFunctionFile); !os.IsNotExist(err) {
		data, readErr := os.ReadFile(currentFunctionFile)
		if readErr == nil && string(data) == functionID {
			t.Error("current_function file should have been cleared after delete")
		}
	}
	t.Log("Verified current_function file was cleared after delete")
}

func TestFunctionIDResolutionPriority(t *testing.T) {
	// Test priority: --function-id flag > NOTTE_FUNCTION_ID env var > current_function file
	tmpFile := createTempFunctionFile(t)

	// Create first function (this sets current_function)
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "priority-test-function1")
	requireSuccess(t, result)

	var createResp1 struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp1); err != nil {
		t.Fatalf("Failed to parse function create response: %v", err)
	}
	functionID1 := createResp1.FunctionID
	defer cleanupFunction(t, functionID1)
	t.Logf("Created first function: %s", functionID1)

	// Create second function (this overwrites current_function)
	result = runCLI(t, "functions", "create", "--file", tmpFile, "--name", "priority-test-function2")
	requireSuccess(t, result)

	var createResp2 struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp2); err != nil {
		t.Fatalf("Failed to parse function create response: %v", err)
	}
	functionID2 := createResp2.FunctionID
	defer cleanupFunction(t, functionID2)
	t.Logf("Created second function: %s", functionID2)

	// Test 1: env var should take priority over file
	// Current function file has functionID2, env var has functionID1
	result = runCLIWithEnv(t, map[string]string{"NOTTE_FUNCTION_ID": functionID1}, "functions", "show")
	requireSuccess(t, result)
	if !containsString(result.Stdout, functionID1) {
		t.Errorf("Expected function1 (%s) when using env var, but got different function", functionID1)
	}
	t.Log("Verified env var takes priority over current_function file")

	// Test 2: --function-id flag should take priority over env var
	result = runCLIWithEnv(t, map[string]string{"NOTTE_FUNCTION_ID": functionID1}, "functions", "show", "--function-id", functionID2)
	requireSuccess(t, result)
	if !containsString(result.Stdout, functionID2) {
		t.Errorf("Expected function2 (%s) when using --function-id flag, but got different function", functionID2)
	}
	t.Log("Verified --function-id flag takes priority over env var")
}

func TestFunctionsUpdate(t *testing.T) {
	tmpFile := createTempFunctionFile(t)

	// Create function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "update-test-function")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID    string `json:"function_id"`
		LatestVersion string `json:"latest_version"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	functionID := createResp.FunctionID
	originalVersion := createResp.LatestVersion
	defer cleanupFunction(t, functionID)
	t.Logf("Created function: %s (version: %s)", functionID, originalVersion)

	// Update function
	result = runCLI(t, "functions", "update", "--function-id", functionID, "--file", tmpFile)
	requireSuccess(t, result)

	var updateResp struct {
		FunctionID    string   `json:"function_id"`
		LatestVersion string   `json:"latest_version"`
		Versions      []string `json:"versions"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &updateResp); err != nil {
		t.Fatalf("Failed to parse update response: %v", err)
	}

	// Version should have changed or versions list should have grown
	if len(updateResp.Versions) < 1 {
		t.Error("Expected at least one version after update")
	}
	t.Logf("Updated function: %s (new version: %s, total versions: %d)", functionID, updateResp.LatestVersion, len(updateResp.Versions))
}

func TestFunctionsConfigureMetadata(t *testing.T) {
	tmpFile := createTempFunctionFile(t)

	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "configure-metadata-source")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	functionID := createResp.FunctionID
	if functionID == "" {
		t.Fatal("No function ID returned from create command")
	}
	defer cleanupFunction(t, functionID)

	type functionMeta struct {
		FunctionID   string  `json:"function_id"`
		Name         *string `json:"name"`
		Description  *string `json:"description"`
		Domain       *string `json:"domain"`
		Instructions *string `json:"instructions"`
		SelfHealing  *bool   `json:"self_healing"`
	}
	parseShow := func(stdout string) functionMeta {
		t.Helper()
		var meta functionMeta
		if err := json.Unmarshal([]byte(stdout), &meta); err != nil {
			t.Fatalf("Failed to parse function show response: %v\nstdout: %s", err, stdout)
		}
		return meta
	}
	ptrVal := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}

	// Each metadata field must be sendable alone against the live endpoint.
	result = runCLI(t, "functions", "configure",
		"--function-id", functionID,
		"--name", "configure-metadata-renamed")
	requireSuccess(t, result)

	result = runCLI(t, "functions", "show", "--function-id", functionID)
	requireSuccess(t, result)
	meta := parseShow(result.Stdout)
	if ptrVal(meta.Name) != "configure-metadata-renamed" {
		t.Fatalf("name after --name configure = %q, want configure-metadata-renamed", ptrVal(meta.Name))
	}

	result = runCLI(t, "functions", "configure",
		"--function-id", functionID,
		"--description", "integration metadata description")
	requireSuccess(t, result)

	result = runCLI(t, "functions", "show", "--function-id", functionID)
	requireSuccess(t, result)
	meta = parseShow(result.Stdout)
	if ptrVal(meta.Description) != "integration metadata description" {
		t.Fatalf("description after --description configure = %q", ptrVal(meta.Description))
	}
	if ptrVal(meta.Name) != "configure-metadata-renamed" {
		t.Fatalf("name changed after --description-only configure: %q", ptrVal(meta.Name))
	}

	result = runCLI(t, "functions", "configure",
		"--function-id", functionID,
		"--domain", "shop.example")
	requireSuccess(t, result)

	result = runCLI(t, "functions", "show", "--function-id", functionID)
	requireSuccess(t, result)
	meta = parseShow(result.Stdout)
	if ptrVal(meta.Domain) != "shop.example" {
		t.Fatalf("domain after --domain configure = %q, want shop.example", ptrVal(meta.Domain))
	}

	result = runCLI(t, "functions", "configure",
		"--function-id", functionID,
		"--run-instructions", "retry the login step")
	requireSuccess(t, result)

	result = runCLI(t, "functions", "show", "--function-id", functionID)
	requireSuccess(t, result)
	meta = parseShow(result.Stdout)
	if ptrVal(meta.Instructions) != "retry the login step" {
		t.Fatalf("instructions after configure = %q", ptrVal(meta.Instructions))
	}

	// CLI-created functions have no agent thread, so the API refuses self-healing.
	result = runCLI(t, "functions", "configure",
		"--function-id", functionID,
		"--self-healing")
	requireFailure(t, result)
	combined := result.Stdout + result.Stderr
	if !containsString(combined, "self_healing") && !containsString(combined, "thread") {
		t.Fatalf("expected API rejection of self-healing on a CLI function, got stdout=%q stderr=%q", result.Stdout, result.Stderr)
	}

	// Empty PATCH and empty string values must fail before hitting a no-op success.
	result = runCLI(t, "functions", "configure", "--function-id", functionID)
	requireFailure(t, result)
	if !containsString(result.Stderr, "nothing to configure") && !containsString(result.Stdout, "nothing to configure") {
		t.Fatalf("expected nothing-to-configure error, got stdout=%q stderr=%q", result.Stdout, result.Stderr)
	}

	result = runCLI(t, "functions", "configure", "--function-id", functionID, "--name", "")
	requireFailure(t, result)
	if !containsString(result.Stderr, "cannot be empty") && !containsString(result.Stdout, "cannot be empty") {
		t.Fatalf("expected empty-name error, got stdout=%q stderr=%q", result.Stdout, result.Stderr)
	}

	t.Log("Function configure metadata path exercised against live API")
}

// --project on create and configure reaches the live API: a function is created
// in a project, moved to another one, then taken out of every project with
// --project "", which the API reads as "no project" rather than "unchanged".
// The names are fixed: the API has no endpoint to delete a project.
func TestFunctionsProject(t *testing.T) {
	tmpFile := createTempFunctionFile(t)
	result := runCLI(t, "functions", "create", "--file", tmpFile,
		"--name", "project-flag-source", "--project", "cli-integration-project-a")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	if createResp.FunctionID == "" {
		t.Fatal("No function ID returned from create command")
	}
	defer cleanupFunction(t, createResp.FunctionID)
	t.Logf("create --project response: %s", result.Stdout)

	result = runCLI(t, "functions", "configure", "--function-id", createResp.FunctionID,
		"--project", "cli-integration-project-b")
	requireSuccess(t, result)
	t.Logf("configure --project response: %s", result.Stdout)

	result = runCLI(t, "functions", "configure", "--function-id", createResp.FunctionID,
		"--project", "")
	requireSuccess(t, result)
	t.Logf("configure --project \"\" response: %s", result.Stdout)
}

func TestFunctionsShowNonexistent(t *testing.T) {
	// Try to show a non-existent function
	result := runCLI(t, "functions", "show", "--function-id", "00000000-0000-0000-0000-000000000000")
	requireFailure(t, result)
	t.Log("Correctly failed to show non-existent function")
}

func TestFunctionsDeleteNonexistent(t *testing.T) {
	// Try to delete a non-existent function
	result := runCLI(t, "functions", "delete", "--function-id", "00000000-0000-0000-0000-000000000000")
	requireFailure(t, result)
	t.Log("Correctly failed to delete non-existent function")
}

func TestFunctionsDeleteAlreadyDeleted(t *testing.T) {
	tmpFile := createTempFunctionFile(t)

	// Create function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "double-delete-test")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	functionID := createResp.FunctionID

	// Delete first time - should succeed
	result = runCLI(t, "functions", "delete", "--function-id", functionID)
	requireSuccess(t, result)
	t.Log("First delete succeeded")

	// Delete second time - should fail
	result = runCLI(t, "functions", "delete", "--function-id", functionID)
	requireFailure(t, result)
	t.Log("Correctly failed on second delete (already deleted)")
}

func TestFunctionsCreateInvalidFile(t *testing.T) {
	// Create a temp file with invalid extension
	tmpFile, err := os.CreateTemp("", "test-function-*.txt")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	if _, err := tmpFile.WriteString("invalid content"); err != nil {
		t.Fatalf("Failed to write function file: %v", err)
	}
	tmpFile.Close()
	defer os.Remove(tmpFile.Name())

	// Try to create function with invalid file
	result := runCLI(t, "functions", "create", "--file", tmpFile.Name(), "--name", "invalid-file-test")
	requireFailure(t, result)
	t.Log("Correctly rejected invalid file type")
}

func TestFunctionsFork(t *testing.T) {
	tmpFile := createTempFunctionFile(t)

	// Create a shared function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "fork-source-function", "--shared")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	sourceFunctionID := createResp.FunctionID
	defer cleanupFunction(t, sourceFunctionID)
	t.Logf("Created source function: %s", sourceFunctionID)

	// Fork the function
	result = runCLI(t, "functions", "fork", "--function-id", sourceFunctionID)
	requireSuccess(t, result)

	var forkResp struct {
		FunctionID          string `json:"function_id"`
		ReferenceFunctionID string `json:"reference_function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &forkResp); err != nil {
		t.Fatalf("Failed to parse fork response: %v", err)
	}

	forkedFunctionID := forkResp.FunctionID
	defer cleanupFunction(t, forkedFunctionID)

	if forkedFunctionID == "" {
		t.Fatal("No function ID returned from fork")
	}
	if forkedFunctionID == sourceFunctionID {
		t.Error("Forked function should have different ID than source")
	}
	t.Logf("Forked function: %s (from: %s)", forkedFunctionID, sourceFunctionID)
}

func TestFunctionsScheduleAndUnschedule(t *testing.T) {
	tmpFile := createTempFunctionFile(t)

	// Create function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "schedule-test-function")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	functionID := createResp.FunctionID
	defer cleanupFunction(t, functionID)
	t.Logf("Created function: %s", functionID)

	// Schedule the function
	result = runCLI(t, "functions", "schedule", "--function-id", functionID, "--cron", "0 * * * ? *")
	requireSuccess(t, result)
	t.Log("Successfully scheduled function")

	// Unschedule the function
	result = runCLI(t, "functions", "unschedule", "--function-id", functionID)
	requireSuccess(t, result)
	t.Log("Successfully unscheduled function")
}

func TestFunctionsNoIDProvided(t *testing.T) {
	// Clear any existing current_function file
	homeDir, err := os.UserHomeDir()
	if err == nil {
		currentFunctionFile := filepath.Join(homeDir, ".notte", "cli", "current_function")
		os.Remove(currentFunctionFile)
	}

	// Clear NOTTE_FUNCTION_ID env var and try to show without --function-id
	result := runCLIWithEnv(t, map[string]string{"NOTTE_FUNCTION_ID": ""}, "functions", "show")
	requireFailure(t, result)

	// Should contain helpful error message
	if !containsString(result.Stderr, "function ID required") && !containsString(result.Stdout, "function ID required") {
		t.Log("Expected error message about function ID being required")
	}
	t.Log("Correctly failed when no function ID is available")
}

func TestFunctionRun(t *testing.T) {
	tmpFile := createTempFunctionFile(t)

	// Create function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "run-test-function")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	functionID := createResp.FunctionID
	defer cleanupFunction(t, functionID)
	t.Logf("Created function: %s", functionID)

	// Run the function
	result = runCLI(t, "functions", "run", "--function-id", functionID)
	requireSuccess(t, result)

	// Parse the run response to verify it contains expected fields
	var runResp map[string]interface{}
	if err := json.Unmarshal([]byte(result.Stdout), &runResp); err != nil {
		t.Fatalf("Failed to parse run response: %v", err)
	}

	t.Logf("Function run response: %+v", runResp)
	t.Log("Successfully ran function")
}

func TestFunctionRunWithVariables(t *testing.T) {
	tmpFile := createTempFunctionFile(t)

	// Create function
	result := runCLI(t, "functions", "create", "--file", tmpFile, "--name", "run-test-function-with-vars")
	requireSuccess(t, result)

	var createResp struct {
		FunctionID string `json:"function_id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &createResp); err != nil {
		t.Fatalf("Failed to parse create response: %v", err)
	}
	functionID := createResp.FunctionID
	defer cleanupFunction(t, functionID)
	t.Logf("Created function: %s", functionID)

	// Test 1: Run with --var flag
	result = runCLI(t, "functions", "run", "--function-id", functionID, "--var", "test=mytest_variable")
	requireSuccess(t, result)

	var runResp map[string]interface{}
	if err := json.Unmarshal([]byte(result.Stdout), &runResp); err != nil {
		t.Fatalf("Failed to parse run response: %v", err)
	}
	t.Logf("Function run response with --var: %+v", runResp)

	// Test 2: Run with --vars JSON
	result = runCLI(t, "functions", "run", "--function-id", functionID, "--vars", `{"test":"json_variable"}`)
	requireSuccess(t, result)

	if err := json.Unmarshal([]byte(result.Stdout), &runResp); err != nil {
		t.Fatalf("Failed to parse run response: %v", err)
	}
	t.Logf("Function run response with --vars: %+v", runResp)

	// Test 3: Run with multiple --var flags. The function only declares
	// "test", so the run fails on "another" and the CLI reports run_failed.
	// runCLI goes through `go run`, which exits 1 whatever the child's code,
	// so check the error code on stderr rather than the exit code. The run it
	// prints must still carry both variables.
	result = runCLI(t, "functions", "run", "--function-id", functionID, "--var", "test=first", "--var", "another=second")
	if result.ExitCode == 0 || !strings.Contains(result.Stderr, `"code":"run_failed"`) {
		t.Fatalf("expected a run_failed error for an undeclared variable, got exit code %d\nstdout: %s\nstderr: %s",
			result.ExitCode, result.Stdout, result.Stderr)
	}

	var multiResp struct {
		Variables map[string]string `json:"variables"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &multiResp); err != nil {
		t.Fatalf("Failed to parse run response: %v", err)
	}
	if multiResp.Variables["test"] != "first" || multiResp.Variables["another"] != "second" {
		t.Errorf("expected both --var values to be sent, got %v", multiResp.Variables)
	}

	t.Log("Successfully ran function with variables")
}

// cleanupFunction deletes a function, ignoring errors (for deferred cleanup)
func cleanupFunction(t *testing.T, functionID string) {
	t.Helper()
	if functionID == "" {
		return
	}
	result := runCLI(t, "functions", "delete", "--function-id", functionID)
	if result.ExitCode != 0 {
		t.Logf("Warning: failed to cleanup function %s: %s", functionID, result.Stderr)
	}
}

// runCLIWithEnv executes the notte CLI with additional environment variables
func runCLIWithEnv(t *testing.T, env map[string]string, args ...string) CLIResult {
	t.Helper()
	return runCLIWithEnvAndTimeout(t, env, 60*time.Second, args...)
}

// runCLIWithEnvAndTimeout executes the notte CLI with additional environment variables and custom timeout
func runCLIWithEnvAndTimeout(t *testing.T, env map[string]string, timeout time.Duration, args ...string) CLIResult {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// Add -o json flag for machine-readable output and --yes to skip confirmations
	fullArgs := append([]string{"-o", "json", "--yes"}, args...)

	cmd := exec.CommandContext(ctx, "go", append([]string{"run", "./cmd/notte"}, fullArgs...)...)
	cmd.Dir = getProjectRoot()

	// Set environment variables
	cmd.Env = append(os.Environ(),
		"NOTTE_API_KEY="+os.Getenv("NOTTE_API_KEY"),
	)
	if apiURL := os.Getenv("NOTTE_API_URL"); apiURL != "" {
		cmd.Env = append(cmd.Env, "NOTTE_API_URL="+apiURL)
	}
	// Add custom env vars
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else if ctx.Err() == context.DeadlineExceeded {
			t.Logf("Command timed out after %v", timeout)
			exitCode = -1
		} else {
			exitCode = -1
		}
	}

	return CLIResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: exitCode,
	}
}
