package cmd

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/nottelabs/notte-cli/internal/testutil"
)

// configureCmd builds a command with the real generated flags on it.
func configureCmd(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	RegisterFunctionConfigureFlags(cmd)
	cmd.SetContext(context.Background())
	t.Cleanup(func() {
		FunctionConfigureName = ""
		FunctionConfigureDescription = ""
		FunctionConfigureDomain = ""
		FunctionConfigureInstructions = ""
		FunctionConfigureResponseFormat = ""
		FunctionConfigureDefaultRuntime = ""
		FunctionConfigureSelfHealing = false
		FunctionConfigureExpectedErrors = []string{}
		FunctionConfigureShared = false
		FunctionConfigureDeletionProtected = false
		FunctionConfigureProject = ""
	})
	return cmd
}

func requestBody(t *testing.T, req testutil.RecordedRequest) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(req.Body), &body); err != nil {
		t.Fatalf("parsing request body %q: %v", req.Body, err)
	}
	return body
}

// Only what was asked for goes on the wire. A PATCH carrying self_healing:false
// because the flag defaults to false would silently disable self-healing on a
// call that meant to set instructions.
func TestFunctionConfigure_SendsOnlyTheFlagsPassed(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := configureCmd(t)
	if err := cmd.Flags().Set("run-instructions", "retry the login step"); err != nil {
		t.Fatalf("setting --run-instructions: %v", err)
	}

	testutil.CaptureOutput(func() {
		if err := runFunctionConfigure(cmd, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	requests := server.Requests("/functions/" + functionIDTest)
	if len(requests) != 1 {
		t.Fatalf("got %d requests, want 1", len(requests))
	}
	if requests[0].Method != "PATCH" {
		t.Errorf("method = %s, want PATCH", requests[0].Method)
	}

	body := requestBody(t, requests[0])
	if body["instructions"] != "retry the login step" {
		t.Errorf("instructions = %v", body["instructions"])
	}
	if _, present := body["self_healing"]; present {
		t.Error("self_healing was sent for a call that did not pass --self-healing")
	}
	if _, present := body["shared"]; present {
		t.Error("shared was sent for a call that did not pass --shared")
	}
}

func TestFunctionConfigure_SendsExplicitSharing(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())
			cmd := configureCmd(t)
			if err := cmd.Flags().Set("shared", value); err != nil {
				t.Fatal(err)
			}
			testutil.CaptureOutput(func() {
				if err := runFunctionConfigure(cmd, nil); err != nil {
					t.Fatal(err)
				}
			})
			requests := server.Requests("/functions/" + functionIDTest)
			if len(requests) != 1 || requests[0].Method != "PATCH" {
				t.Fatalf("unexpected requests: %+v", requests)
			}
			body := requestBody(t, requests[0])
			if len(body) != 1 || body["shared"] != (value == "true") {
				t.Fatalf("unexpected sharing body: %+v", body)
			}
		})
	}
}

// Turning it off has to be expressible, and --self-healing=false is the only
// spelling: the field is nullable with no server-side default, so an absent
// field means "leave it alone" rather than "off".
func TestFunctionConfigure_SendsSelfHealingFalseWhenSetExplicitly(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := configureCmd(t)
	if err := cmd.Flags().Set("self-healing", "false"); err != nil {
		t.Fatalf("setting --self-healing: %v", err)
	}

	testutil.CaptureOutput(func() {
		if err := runFunctionConfigure(cmd, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	body := requestBody(t, server.Requests("/functions/" + functionIDTest)[0])
	value, present := body["self_healing"]
	if !present {
		t.Fatal("self_healing was not sent despite --self-healing=false")
	}
	if value != false {
		t.Errorf("self_healing = %v, want false", value)
	}
}

// An empty PATCH is a 200 that changed nothing, which reads as success for a
// command that did not do what the caller meant.
func TestFunctionConfigure_RefusesToSendNothing(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

	err := runFunctionConfigure(configureCmd(t), nil)
	if err == nil {
		t.Fatal("expected an error when no configure flags are passed")
	}
	if !strings.Contains(err.Error(), "nothing to configure") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(server.Requests("/functions/"+functionIDTest)) != 0 {
		t.Error("an empty configure still reached the API")
	}
}

// Metadata fields added by the OpenAPI regen must be sendable on their own;
// otherwise configure only works when paired with the older flags.
func TestFunctionConfigure_SendsMetadataFieldsAlone(t *testing.T) {
	for _, tc := range []struct {
		flag  string
		value string
		field string
	}{
		{flag: "name", value: "checkout", field: "name"},
		{flag: "description", value: "buys the cart", field: "description"},
		{flag: "domain", value: "shop.example", field: "domain"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

			origFormat := outputFormat
			outputFormat = "json"
			t.Cleanup(func() { outputFormat = origFormat })

			cmd := configureCmd(t)
			if err := cmd.Flags().Set(tc.flag, tc.value); err != nil {
				t.Fatalf("setting --%s: %v", tc.flag, err)
			}

			testutil.CaptureOutput(func() {
				if err := runFunctionConfigure(cmd, nil); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})

			body := requestBody(t, server.Requests("/functions/" + functionIDTest)[0])
			if body[tc.field] != tc.value {
				t.Errorf("%s = %v, want %q", tc.field, body[tc.field], tc.value)
			}
			for _, absent := range []string{"instructions", "self_healing", "name", "description", "domain", "response_format"} {
				if absent == tc.field {
					continue
				}
				if _, present := body[absent]; present {
					t.Errorf("%s was sent for a call that only passed --%s", absent, tc.flag)
				}
			}
		})
	}
}

// --response-format must be sendable alone, as a JSON object on the PATCH body.
func TestFunctionConfigure_SendsResponseFormatAlone(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	schema := `{"type":"object","properties":{"ok":{"type":"boolean"}}}`
	cmd := configureCmd(t)
	if err := cmd.Flags().Set("response-format", schema); err != nil {
		t.Fatalf("setting --response-format: %v", err)
	}

	testutil.CaptureOutput(func() {
		if err := runFunctionConfigure(cmd, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	body := requestBody(t, server.Requests("/functions/" + functionIDTest)[0])
	got, ok := body["response_format"].(map[string]any)
	if !ok {
		t.Fatalf("response_format = %T %v, want object", body["response_format"], body["response_format"])
	}
	if got["type"] != "object" {
		t.Errorf("response_format.type = %v, want object", got["type"])
	}
	for _, absent := range []string{"instructions", "self_healing", "name", "description", "domain"} {
		if _, present := body[absent]; present {
			t.Errorf("%s was sent for a call that only passed --response-format", absent)
		}
	}
}

// Response schemas are arbitrary JSON Schema documents, so a numeric constraint
// may be larger than a float64 can represent exactly. The configure builder
// must preserve that token on the wire rather than round it during decoding.
func TestFunctionConfigure_PreservesLargeResponseSchemaInteger(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := configureCmd(t)
	if err := cmd.Flags().Set(
		"response-format",
		`{"type":"object","properties":{"id":{"const":9007199254740993}}}`,
	); err != nil {
		t.Fatalf("setting --response-format: %v", err)
	}

	testutil.CaptureOutput(func() {
		if err := runFunctionConfigure(cmd, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	body := server.Requests("/functions/" + functionIDTest)[0].Body
	if !strings.Contains(body, `"const":9007199254740993`) {
		t.Errorf("response schema integer was changed on the wire: %s", body)
	}
}

// The generated builder sends an optional string only when it is non-empty, so
// `--flag ""` would reach the API as an empty PATCH: 200, nothing changed, and
// the caller told it worked. Refused up front instead.
func TestFunctionConfigure_RejectsEmptyStringFlags(t *testing.T) {
	for _, flag := range []string{"name", "description", "domain", "run-instructions"} {
		t.Run(flag, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

			cmd := configureCmd(t)
			if err := cmd.Flags().Set(flag, ""); err != nil {
				t.Fatalf("setting --%s: %v", flag, err)
			}

			err := runFunctionConfigure(cmd, nil)
			if err == nil {
				t.Fatalf("expected an error for --%s \"\"", flag)
			}
			if !strings.Contains(err.Error(), "cannot be empty") {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(server.Requests("/functions/"+functionIDTest)) != 0 {
				t.Errorf("an empty --%s still reached the API", flag)
			}
		})
	}
}

func TestFunctionRollback_SendsVersion(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest+"/rollback", 200, functionJSON())

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() {
		outputFormat = origFormat
		FunctionRollbackVersion = ""
	})

	cmd := &cobra.Command{}
	RegisterFunctionRollbackFlags(cmd)
	cmd.SetContext(context.Background())
	if err := cmd.Flags().Set("version", "v20260824_104232"); err != nil {
		t.Fatalf("setting --version: %v", err)
	}

	testutil.CaptureOutput(func() {
		if err := runFunctionRollback(cmd, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	requests := server.Requests("/functions/" + functionIDTest + "/rollback")
	if len(requests) != 1 {
		t.Fatalf("got %d requests, want 1", len(requests))
	}
	if got := requestBody(t, requests[0])["version"]; got != "v20260824_104232" {
		t.Errorf("version = %v, want v20260824_104232", got)
	}
}

func TestFunctionHealth_ReadsTheRuntime(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/health", 200,
		`{"status":"ok","reachable":true,"latency_ms":12,"python_version":"3.13.1","packages":[{"import_name":"notte_sdk","installed":true}],"stdlib_modules":[],"reserved_env_names":[],"runtime_digest":"abc"}`)

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	stdout, _ := testutil.CaptureOutput(func() {
		if err := runFunctionHealth(cmd, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(stdout, "3.13.1") {
		t.Errorf("expected the runtime's python version in the output, got %q", stdout)
	}
	if len(server.Requests("/functions/health")) != 1 {
		t.Error("health did not call /functions/health")
	}
}

// --no-stream controls local log output. Startup always requests a stream so
// the runner can acknowledge execution before the function finishes.
func TestFunctionRun_AlwaysStartsWithStream(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noStream bool
		want     any
	}{
		{name: "default", noStream: false, want: true},
		{name: "--no-stream", noStream: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest+"/runs/start", 200, functionRunJSON())

			origFormat := outputFormat
			origNoStream := functionRunNoStream
			outputFormat = "json"
			functionRunNoStream = tc.noStream
			t.Cleanup(func() {
				outputFormat = origFormat
				functionRunNoStream = origNoStream
			})

			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())

			testutil.CaptureOutput(func() {
				if err := runFunctionRun(cmd, nil); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})

			requests := server.Requests("/functions/" + functionIDTest + "/runs/start")
			if len(requests) != 1 {
				t.Fatalf("got %d requests, want 1", len(requests))
			}
			body := requestBody(t, requests[0])
			got, present := body["stream"]
			if !present {
				t.Fatal("stream was not sent")
			}
			if got != tc.want {
				t.Errorf("stream = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFunctionRun_SendsRuntimeOnlyWhenSet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		runtime string
		want    any
	}{
		{name: "default omits runtime", runtime: "", want: nil},
		{name: "--runtime standard is sent", runtime: "standard", want: "standard"},
		{name: "--runtime extended is sent", runtime: "extended", want: "extended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest+"/runs/start", 200, functionRunJSON())

			origFormat := outputFormat
			origRuntime := functionRunRuntime
			outputFormat = "json"
			functionRunRuntime = tc.runtime
			t.Cleanup(func() {
				outputFormat = origFormat
				functionRunRuntime = origRuntime
			})

			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())

			testutil.CaptureOutput(func() {
				if err := runFunctionRun(cmd, nil); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})

			requests := server.Requests("/functions/" + functionIDTest + "/runs/start")
			if len(requests) != 1 {
				t.Fatalf("got %d requests, want 1", len(requests))
			}
			body := requestBody(t, requests[0])
			got, present := body["runtime"]
			if tc.want == nil {
				if present {
					t.Errorf("runtime was sent as %v without --runtime", got)
				}
				return
			}
			if !present {
				t.Fatal("runtime was not sent despite --runtime")
			}
			if got != tc.want {
				t.Errorf("runtime = %v, want %v", got, tc.want)
			}
		})
	}
}

// Without --version the request is what it always was, and the API runs the
// live version. With it the version travels unchanged, whatever its form.
func TestFunctionRun_SendsVersionOnlyWhenSet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		want    any
	}{
		{name: "default omits version", version: "", want: nil},
		{name: "--version 3 is sent", version: "3", want: "3"},
		{name: "a version that is not a number is sent as written", version: "8-preview", want: "8-preview"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest+"/runs/start", 200, functionRunJSON())

			origFormat := outputFormat
			origVersion := functionRunVersion
			outputFormat = "json"
			functionRunVersion = tc.version
			t.Cleanup(func() {
				outputFormat = origFormat
				functionRunVersion = origVersion
			})

			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())

			testutil.CaptureOutput(func() {
				if err := runFunctionRun(cmd, nil); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})

			requests := server.Requests("/functions/" + functionIDTest + "/runs/start")
			if len(requests) != 1 {
				t.Fatalf("got %d requests, want 1", len(requests))
			}
			body := requestBody(t, requests[0])
			got, present := body["version"]
			if tc.want == nil {
				if present {
					t.Errorf("version was sent as %v without --version", got)
				}
				return
			}
			if !present {
				t.Fatal("version was not sent despite --version")
			}
			if got != tc.want {
				t.Errorf("version = %v, want %v", got, tc.want)
			}
		})
	}
}

// The flag is bound to the value the request reads, and its help reads as
// written: only the first back-quoted word is taken as the value's name.
func TestFunctionRun_VersionFlag(t *testing.T) {
	flag := functionsRunCmd.Flags().Lookup("version")
	if flag == nil {
		t.Fatal("functions run has no --version flag")
	}
	if flag.DefValue != "" {
		t.Errorf("--version defaults to %q, want no version", flag.DefValue)
	}
	name, usage := pflag.UnquoteUsage(flag)
	want := "Run this version instead of the live one. Only the function's owner can run another version, including the preview of an open pull request (see `notte functions git`)."
	if name != "version" || usage != want {
		t.Errorf("--version <%s> help = %q, want %q", name, usage, want)
	}

	origVersion := functionRunVersion
	t.Cleanup(func() {
		_ = flag.Value.Set(origVersion)
		flag.Changed = false
	})
	if err := functionsRunCmd.Flags().Set("version", "8"); err != nil {
		t.Fatal(err)
	}
	if functionRunVersion != "8" {
		t.Errorf("--version 8 set the run version to %q", functionRunVersion)
	}
}

func TestFunctionRun_RejectsUnknownRuntime(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest+"/runs/start", 200, functionRunJSON())

	origRuntime := functionRunRuntime
	functionRunRuntime = "lambda"
	t.Cleanup(func() { functionRunRuntime = origRuntime })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	err := runFunctionRun(cmd, nil)
	if err == nil {
		t.Fatal("expected an error for an unknown runtime")
	}
	if !strings.Contains(err.Error(), "invalid --runtime") {
		t.Errorf("error = %q, want it to mention invalid --runtime", err)
	}
	if got := server.Requests("/functions/" + functionIDTest + "/runs/start"); len(got) != 0 {
		t.Errorf("sent %d requests despite an invalid runtime, want 0", len(got))
	}
}

// --default-runtime is the whole point of a call that passes only it, so the
// "nothing to configure" guard has to count it as a change.
func TestFunctionConfigure_SendsDefaultRuntimeAlone(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

	origFormat := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = origFormat })

	cmd := configureCmd(t)
	if err := cmd.Flags().Set("default-runtime", "extended"); err != nil {
		t.Fatalf("setting --default-runtime: %v", err)
	}

	testutil.CaptureOutput(func() {
		if err := runFunctionConfigure(cmd, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	requests := server.Requests("/functions/" + functionIDTest)
	if len(requests) != 1 {
		t.Fatalf("got %d requests, want 1", len(requests))
	}
	body := requestBody(t, requests[0])
	if body["default_runtime"] != "extended" {
		t.Errorf("default_runtime = %v, want extended", body["default_runtime"])
	}
}

// --expected-errors alone is a change, and an explicitly empty value sends []
// so the stored list is cleared rather than left unchanged.
func TestFunctionConfigure_SendsExpectedErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		want  []any
	}{
		{"set", "ValueError,LookupError", []any{"ValueError", "LookupError"}},
		{"clear", "", []any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

			origFormat := outputFormat
			outputFormat = "json"
			t.Cleanup(func() { outputFormat = origFormat })

			cmd := configureCmd(t)
			if err := cmd.Flags().Set("expected-errors", tc.value); err != nil {
				t.Fatalf("setting --expected-errors: %v", err)
			}

			testutil.CaptureOutput(func() {
				if err := runFunctionConfigure(cmd, nil); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})

			requests := server.Requests("/functions/" + functionIDTest)
			if len(requests) != 1 {
				t.Fatalf("got %d requests, want 1", len(requests))
			}
			body := requestBody(t, requests[0])
			got, ok := body["expected_errors"].([]any)
			if !ok || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("expected_errors = %#v, want %#v", body["expected_errors"], tc.want)
			}
		})
	}
}

func TestFunctionConfigure_RejectsUnknownDefaultRuntime(t *testing.T) {
	server := setupFunctionTest(t)
	server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

	cmd := configureCmd(t)
	if err := cmd.Flags().Set("default-runtime", "lambda"); err != nil {
		t.Fatalf("setting --default-runtime: %v", err)
	}

	err := runFunctionConfigure(cmd, nil)
	if err == nil {
		t.Fatal("expected an error for an unknown default runtime")
	}
	if !strings.Contains(err.Error(), "invalid --default-runtime") {
		t.Errorf("error = %q, want it to mention invalid --default-runtime", err)
	}
	if got := server.Requests("/functions/" + functionIDTest); len(got) != 0 {
		t.Errorf("sent %d requests despite an invalid runtime, want 0", len(got))
	}
}

// --deletion-protected=false is a deliberate write, so it must reach the API
// instead of reading as "flag not passed".
func TestFunctionConfigure_SendsDeletionProtectionWhenSetExplicitly(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

			origFormat := outputFormat
			outputFormat = "json"
			t.Cleanup(func() { outputFormat = origFormat })

			cmd := configureCmd(t)
			if err := cmd.Flags().Set("deletion-protected", value); err != nil {
				t.Fatalf("setting --deletion-protected: %v", err)
			}

			testutil.CaptureOutput(func() {
				if err := runFunctionConfigure(cmd, nil); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})

			requests := server.Requests("/functions/" + functionIDTest)
			if len(requests) != 1 {
				t.Fatalf("got %d requests, want 1", len(requests))
			}
			body := requestBody(t, requests[0])
			if got := body["deletion_protected"]; got != (value == "true") {
				t.Errorf("deletion_protected = %v, want %s", got, value)
			}
			if _, present := body["self_healing"]; present {
				t.Error("self_healing was sent for a call that did not pass --self-healing")
			}
		})
	}
}

// A refused delete says why, so the caller knows protection is what to turn off.
func TestFunctionDelete_ReportsDeletionProtection(t *testing.T) {
	server := setupFunctionTest(t)
	detail := "The function has deletion protection on. Turn it off to delete this function."
	server.AddResponse("/functions/"+functionIDTest, 409, `{"detail":"`+detail+`"}`)

	origSkip := skipConfirmation
	skipConfirmation = true
	t.Cleanup(func() { skipConfirmation = origSkip })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	err := runFunctionDelete(cmd, nil)
	if err == nil {
		t.Fatal("expected the refused delete to fail")
	}
	if !strings.Contains(err.Error(), "deletion protection") {
		t.Errorf("error = %q, want it to name deletion protection", err)
	}
}

// --project alone is a change, and an explicitly empty value is sent as ""
// because the API reads it as "take the function out of every project".
func TestFunctionConfigure_SendsProject(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
	}{
		{"set", "Scrapers"},
		{"clear", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := setupFunctionTest(t)
			server.AddResponse("/functions/"+functionIDTest, 200, functionJSON())

			origFormat := outputFormat
			outputFormat = "json"
			t.Cleanup(func() { outputFormat = origFormat })

			cmd := configureCmd(t)
			if err := cmd.Flags().Set("project", tc.value); err != nil {
				t.Fatalf("setting --project: %v", err)
			}

			testutil.CaptureOutput(func() {
				if err := runFunctionConfigure(cmd, nil); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})

			requests := server.Requests("/functions/" + functionIDTest)
			if len(requests) != 1 {
				t.Fatalf("got %d requests, want 1", len(requests))
			}
			body := requestBody(t, requests[0])
			got, ok := body["project"]
			if !ok {
				t.Fatalf("project missing from body %v", body)
			}
			if got != tc.value {
				t.Errorf("project = %v, want %q", got, tc.value)
			}
			if len(body) != 1 {
				t.Errorf("body = %v, want only project", body)
			}
		})
	}
}
