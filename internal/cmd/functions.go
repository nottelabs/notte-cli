package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/config"
)

var (
	functionID               string
	functionRunID            string
	functionMetadataJSON     string
	functionRunVariables     []string // Variables as key=value pairs
	functionRunVariablesJSON string   // Variables as JSON string
	functionRunNoStream      bool     // Opt out of log streaming
	functionRunRuntime       string   // Which execution runtime to run on
	functionRunVersion       string   // Which version to run instead of the live one
	functionRunNoWait        bool
	functionSecretValue      string
	functionDownloadVersion  string
)

// GetCurrentFunctionID returns the function ID from flag, env var, or file (in priority order)
func GetCurrentFunctionID() string {
	// 1. Check --function-id flag (already in functionID variable if set)
	if functionID != "" {
		return functionID
	}

	// 2. Check NOTTE_FUNCTION_ID env var
	if envID := os.Getenv(config.EnvFunctionID); envID != "" {
		return envID
	}

	// 3. Check current_function file
	configDir, err := config.Dir()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(configDir, config.CurrentFunctionFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// setCurrentFunction saves the function ID to the current_function file
func setCurrentFunction(id string) error {
	configDir, err := config.Dir()
	if err != nil {
		return err
	}
	// Ensure directory exists
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(configDir, config.CurrentFunctionFile), []byte(id), 0o600)
}

// clearCurrentFunction removes the current_function file
func clearCurrentFunction() error {
	configDir, err := config.Dir()
	if err != nil {
		return err
	}
	path := filepath.Join(configDir, config.CurrentFunctionFile)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// RequireFunctionID ensures a function ID is available from flag, env, or file
func RequireFunctionID() error {
	functionID = GetCurrentFunctionID()
	if functionID == "" {
		return errUsage("function ID required: use --function-id flag, set NOTTE_FUNCTION_ID env var, or create a function first")
	}
	return nil
}

var functionsCmd = &cobra.Command{
	Use:     "functions",
	Aliases: []string{"function"},
	Short:   "Manage functions",
	Long:    "List, create, and operate on functions.",
}

var functionsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List functions",
	RunE:  runFunctionsList,
}

var functionsCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new function",
	RunE:  runFunctionsCreate,
}

var functionsShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show function details",
	Args:  cobra.NoArgs,
	RunE:  runFunctionShow,
}

var functionsDownloadCmd = &cobra.Command{
	Use:   "download <file-path>",
	Short: "Download function code to disk",
	Args:  cobra.ExactArgs(1),
	RunE:  runFunctionDownload,
}

var functionsUpdateCmd = &cobra.Command{
	Use:   "update",
	Short: "Update function",
	Args:  cobra.NoArgs,
	RunE:  runFunctionUpdate,
}

var functionsConfigureCmd = &cobra.Command{
	Use:   "configure",
	Short: "Update function metadata",
	Long: "Update a function's metadata.\n\n" +
		"Pass any of --name, --description, --domain, --run-instructions, --default-runtime, --response-format, --self-healing, --deletion-protected, or --shared. " +
		"Only the flags you pass are sent; omitted fields are left unchanged.\n\n" +
		"--shared enables a public code/fork link; --shared=false disables it. " +
		"Code literals become public. Runs, results and runtime secrets stay private. " +
		"This does not enable public execution.\n\n" +
		"--deletion-protected refuses deletes until it is turned off with --deletion-protected=false, " +
		"which takes the key of a workspace admin or owner.\n\n" +
		"--run-instructions is documentation for whoever calls the function - how long a " +
		"run takes, what each variable is for, which sites it trips over. It is not " +
		"input to the self-healing agent.\n\n" +
		"--default-runtime is the runtime every run of this function uses unless that run " +
		"passes `functions run --runtime`.\n\n" +
		"--response-format is the JSON Schema of what run() returns (inline JSON, @file, or - for stdin).",
	Args: cobra.NoArgs,
	RunE: runFunctionConfigure,
}

var functionsRollbackCmd = &cobra.Command{
	Use:   "rollback",
	Short: "Restore an earlier version of the function",
	Args:  cobra.NoArgs,
	RunE:  runFunctionRollback,
}

var functionsHealthCmd = &cobra.Command{
	Use:   "health",
	Short: "Show the function runtime's health and available packages",
	Args:  cobra.NoArgs,
	RunE:  runFunctionHealth,
}

var functionsDeleteCmd = &cobra.Command{
	Use:   "delete",
	Short: "Delete function",
	Args:  cobra.NoArgs,
	RunE:  runFunctionDelete,
}

var functionsRunCmd = &cobra.Command{
	Use:   "run",
	Short: "Run the function",
	Long:  "Start the function, print its run ID, and poll until it finishes.\nUse --no-wait to return after startup, then run-metadata --wait to wait separately.\n--timeout limits each API request, not the total execution time.\nInterrupting the CLI does not stop the function; use run-stop to cancel it.",
	Args:  cobra.NoArgs,
	RunE:  runFunctionRun,
}

var functionsRunsCmd = &cobra.Command{
	Use:   "runs",
	Short: "List function runs",
	Args:  cobra.NoArgs,
	RunE:  runFunctionRuns,
}

var functionsForkCmd = &cobra.Command{
	Use:   "fork",
	Short: "Fork/duplicate the function",
	Args:  cobra.NoArgs,
	RunE:  runFunctionFork,
}

var functionsRunStopCmd = &cobra.Command{
	Use:   "run-stop",
	Short: "Stop a function run",
	Args:  cobra.NoArgs,
	RunE:  runFunctionRunStop,
}

var functionsRunMetadataCmd = &cobra.Command{
	Use:   "run-metadata",
	Short: "Get function run metadata",
	Args:  cobra.NoArgs,
	RunE:  runFunctionRunMetadata,
}

var functionsRunMetadataUpdateCmd = &cobra.Command{
	Use:   "run-metadata-update",
	Short: "Update function run metadata",
	Args:  cobra.NoArgs,
	Example: `  # Direct JSON
  notte functions run-metadata-update --function-id <function-id> --run-id <run-id> --data '{"key": "value"}'

  # From file
  notte functions run-metadata-update --function-id <function-id> --run-id <run-id> --data @metadata.json

  # From stdin
  echo '{"key": "value"}' | notte functions run-metadata-update --function-id <function-id> --run-id <run-id>`,
	RunE:   runFunctionRunMetadataUpdate,
	Hidden: true,
}

var functionsScheduleCmd = &cobra.Command{
	Use:   "schedule",
	Short: "Set a cron schedule for the function",
	Args:  cobra.NoArgs,
	RunE:  runFunctionSchedule,
}

var functionsUnscheduleCmd = &cobra.Command{
	Use:   "unschedule",
	Short: "Remove the schedule from the function",
	Args:  cobra.NoArgs,
	RunE:  runFunctionUnschedule,
}

var functionSecretsCmd = &cobra.Command{
	Use:   "secrets",
	Short: "Manage function environment secrets",
}

var functionSecretsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List function environment secrets",
	Args:  cobra.NoArgs,
	RunE:  runFunctionSecretsList,
}

var functionSecretsGetCmd = &cobra.Command{
	Use:   "get <name>",
	Short: "Get a function environment secret value",
	Args:  cobra.ExactArgs(1),
	RunE:  runFunctionSecretsGet,
}

var functionSecretsSetCmd = &cobra.Command{
	Use:   "set <name> [value]",
	Short: "Set a function environment secret",
	Args:  cobra.RangeArgs(1, 2),
	RunE:  runFunctionSecretsSet,
}

var functionSecretsDeleteCmd = &cobra.Command{
	Use:     "delete <secret-id>",
	Aliases: []string{"rm"},
	Short:   "Delete a function environment secret",
	Args:    cobra.ExactArgs(1),
	RunE:    runFunctionSecretsDelete,
}

func init() {
	rootCmd.AddCommand(functionsCmd)
	functionsCmd.AddCommand(functionsListCmd)
	registerPaginationFlags(functionsListCmd)
	registerFilterFlag(functionsListCmd, flagIncludeDeleted, "", "Include deleted functions")

	functionsCmd.AddCommand(functionsCreateCmd)
	functionsCmd.AddCommand(functionsShowCmd)
	functionsCmd.AddCommand(functionsDownloadCmd)
	functionsCmd.AddCommand(functionsUpdateCmd)
	functionsCmd.AddCommand(functionsConfigureCmd)
	functionsCmd.AddCommand(functionsRollbackCmd)
	functionsCmd.AddCommand(functionsHealthCmd)
	functionsCmd.AddCommand(functionsDeleteCmd)
	functionsCmd.AddCommand(functionsRunCmd)
	functionsCmd.AddCommand(functionsRunsCmd)
	registerPaginationFlags(functionsRunsCmd)
	registerFilterFlag(functionsRunsCmd, flagRunning, "", "Only show runs that are still executing")

	functionsCmd.AddCommand(functionsForkCmd)
	functionsCmd.AddCommand(functionsRunStopCmd)
	functionsCmd.AddCommand(functionsRunMetadataCmd)
	functionsCmd.AddCommand(functionsRunMetadataUpdateCmd)
	functionsCmd.AddCommand(functionsScheduleCmd)
	functionsCmd.AddCommand(functionsUnscheduleCmd)
	functionsCmd.AddCommand(functionSecretsCmd)
	functionSecretsCmd.AddCommand(functionSecretsListCmd)
	functionSecretsCmd.AddCommand(functionSecretsGetCmd)
	functionSecretsCmd.AddCommand(functionSecretsSetCmd)
	functionSecretsCmd.AddCommand(functionSecretsDeleteCmd)

	// Create command flags
	RegisterFunctionCreateFlags(functionsCreateCmd)

	// Show command flags
	functionsShowCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")

	// Download command flags
	functionsDownloadCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	functionsDownloadCmd.Flags().StringVar(&functionDownloadVersion, "version", "", "Function version (defaults to latest)")

	// Update command flags
	functionsUpdateCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	RegisterFunctionUpdateFlags(functionsUpdateCmd)

	// Configure command flags
	functionsConfigureCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	RegisterFunctionConfigureFlags(functionsConfigureCmd)

	// Rollback command flags
	functionsRollbackCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	RegisterFunctionRollbackFlags(functionsRollbackCmd)
	_ = functionsRollbackCmd.MarkFlagRequired("version")

	// Delete command flags
	functionsDeleteCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")

	// Run command flags
	functionsRunCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	functionsRunCmd.Flags().StringArrayVar(&functionRunVariables, "var", []string{}, "Variable as key=value pair (can be used multiple times)")
	functionsRunCmd.Flags().StringVar(&functionRunVariablesJSON, "vars", "", "Variables as JSON object string")
	functionsRunCmd.Flags().BoolVar(&functionRunNoStream, "no-stream", false, "Suppress log output while waiting for the final run metadata")
	functionsRunCmd.Flags().BoolVar(&functionRunNoWait, "no-wait", false, "Return the run ID after startup without waiting for completion")
	for _, cmd := range []*cobra.Command{functionsRunCmd, functionsRunMetadataCmd} {
		cmd.Flags().Duration("wait-timeout", 0, "Maximum time to wait for completion (e.g. 30m; 0 waits indefinitely)")
	}
	functionsRunMetadataCmd.Flags().Bool("wait", false, "Poll until the run finishes; --timeout applies to each request")
	functionsRunMetadataCmd.Flags().Bool("no-stream", false, "Suppress log output while waiting for the final run metadata")
	functionsRunCmd.Flags().StringVar(&functionRunRuntime, "runtime", "", fmt.Sprintf("Run on %s for this run only, overriding the function's default-runtime", strings.Join(runtimeValues, " or ")))
	_ = functionsRunCmd.RegisterFlagCompletionFunc("runtime", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return runtimeValues, cobra.ShellCompDirectiveNoFileComp
	})
	// The first back-quoted word names the value in --help; the rest print as written.
	functionsRunCmd.Flags().StringVar(&functionRunVersion, "version", "", "Run this `version` instead of the live one. Only the function's owner can run another version, including the preview of an open pull request (see `notte functions git`).")

	// Runs command flags
	functionsRunsCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")

	// Fork command flags
	functionsForkCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")

	// Run-stop command flags
	functionsRunStopCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	functionsRunStopCmd.Flags().StringVar(&functionRunID, "run-id", "", "Run ID (required)")
	_ = functionsRunStopCmd.MarkFlagRequired("run-id")

	// Run-metadata command flags
	functionsRunMetadataCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	functionsRunMetadataCmd.Flags().StringVar(&functionRunID, "run-id", "", "Run ID (required)")
	_ = functionsRunMetadataCmd.MarkFlagRequired("run-id")

	// Run-metadata-update command flags
	functionsRunMetadataUpdateCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	functionsRunMetadataUpdateCmd.Flags().StringVar(&functionRunID, "run-id", "", "Run ID (required)")
	_ = functionsRunMetadataUpdateCmd.MarkFlagRequired("run-id")
	functionsRunMetadataUpdateCmd.Flags().StringVar(&functionMetadataJSON, "data", "", "JSON metadata, @file, or '-' for stdin")

	// Schedule command flags
	functionsScheduleCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	RegisterFunctionScheduleSetFlags(functionsScheduleCmd)
	_ = functionsScheduleCmd.MarkFlagRequired("cron")

	// Unschedule command flags
	functionsUnscheduleCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")

	// Function secrets command flags
	functionSecretsSetCmd.Flags().StringVar(&functionSecretValue, "value", "", "Secret value")
}

func runFunctionsList(cmd *cobra.Command, args []string) error {
	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	page, err := getPageFlag(cmd)
	if err != nil {
		return err
	}
	pageSize, err := getPageSizeFlag(cmd)
	if err != nil {
		return err
	}
	params := &api.ListFunctionsParams{
		Page:     page,
		PageSize: pageSize,
	}
	params.OnlyActive = resolveOnlyActive(cmd, flagIncludeDeleted, true)
	resp, err := client.Client().ListFunctionsWithResponse(ctx, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	var items []api.FunctionListItemResponse
	if resp.JSON200 != nil {
		items = resp.JSON200.Items
	}
	if printed, err := PrintListOrEmpty(items, "No functions", "notte functions create --file <path>"); err != nil {
		return err
	} else if printed {
		return nil
	}

	if err := render(items); err != nil {
		return err
	}
	noteNextPage(cmd, resp.JSON200 != nil && resp.JSON200.HasNext)
	return nil
}

func runFunctionsCreate(cmd *cobra.Command, args []string) error {
	client, err := GetClient()
	if err != nil {
		return err
	}

	body, contentType, err := BuildFunctionCreateBody(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionCreateParams{}
	resp, err := client.Client().FunctionCreateWithBodyWithResponse(
		ctx,
		params,
		contentType,
		body,
	)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	// Save function ID as current function
	if resp.JSON200 != nil && resp.JSON200.FunctionId != "" {
		if err := setCurrentFunction(resp.JSON200.FunctionId); err != nil {
			PrintInfo(fmt.Sprintf("Warning: could not save current function: %v", err))
		}
	}

	return functionDone("Created", resp.JSON200)
}

// functionDone reports a change to a function and prints the function.
func functionDone(verb string, function *api.FunctionResponse) error {
	if function == nil {
		return render(function)
	}
	return renderDone(verb+" function "+function.FunctionId, function)
}

func runFunctionShow(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionDownloadUrlParams{}
	resp, err := client.Client().FunctionDownloadUrlWithResponse(ctx, functionID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return render(resp.JSON200)
}

func runFunctionDownload(cmd *cobra.Command, args []string) error {
	outputPath := args[0]
	if !strings.HasSuffix(outputPath, ".py") {
		return errUsage("file path must end with .py")
	}

	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionDownloadUrlParams{}
	if functionDownloadVersion != "" {
		params.Version = &functionDownloadVersion
	}
	resp, err := client.Client().FunctionDownloadUrlWithResponse(ctx, functionID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}
	if resp.JSON200 == nil || resp.JSON200.Url == "" {
		return errors.New("no download URL in response")
	}

	if err := downloadFileWithContext(ctx, resp.JSON200.Url, outputPath); err != nil {
		return fmt.Errorf("failed to download function: %w", err)
	}
	downloadedVersion := functionDownloadVersion
	if downloadedVersion == "" {
		downloadedVersion = resp.JSON200.LatestVersion
	}

	return printDone(fmt.Sprintf("Downloaded function %s (%s) to %s", functionID, versionLabel(downloadedVersion), outputPath), map[string]any{
		"function_id": functionID,
		"path":        outputPath,
		"version":     downloadedVersion,
		"success":     true,
	}, fmt.Sprintf("notte functions update --function-id %s --file %s", functionID, outputPath))
}

func runFunctionUpdate(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	body, contentType, err := BuildFunctionUpdateBody(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionUpdateParams{}
	resp, err := client.Client().FunctionUpdateWithBodyWithResponse(
		ctx,
		functionID,
		params,
		contentType,
		body,
	)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	if resp.JSON200 != nil {
		warnAboutScheduleInputs(ctx, client, resp.JSON200.Variables)
	}
	return functionDone("Updated", resp.JSON200)
}

// runtimeValues are the runtimes a function can execute on. The request bodies
// type `runtime` and `default_runtime` as plain strings, so the set is taken
// from the enum the responses still carry. Prefixed constants on purpose: the
// unprefixed `Standard`/`Extended` pair has already been reassigned to a
// different type by one regeneration, which a rename would catch but a silent
// retyping would not.
var runtimeValues = []string{
	string(api.FunctionResponseDefaultRuntimeStandard),
	string(api.FunctionResponseDefaultRuntimeExtended),
}

// validateRuntime rejects an unknown runtime locally so a typo costs a message
// rather than a 422. The cost is an edit here if the API grows a third runtime.
func validateRuntime(flagName, value string) error {
	for _, v := range runtimeValues {
		if value == v {
			return nil
		}
	}
	return errUsage("invalid --%s %q: expected %s", flagName, value, strings.Join(runtimeValues, " or "))
}

func runFunctionConfigure(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	// An empty PATCH is accepted by the API and changes nothing, which reads as
	// success for a command that did not do what the caller meant.
	stringFlags := []struct {
		name  string
		value string
	}{
		{"name", FunctionConfigureName},
		{"description", FunctionConfigureDescription},
		{"domain", FunctionConfigureDomain},
		{"run-instructions", FunctionConfigureInstructions},
		{"default-runtime", FunctionConfigureDefaultRuntime},
	}
	anyChanged := cmd.Flags().Changed("self-healing") || cmd.Flags().Changed("response-format") || cmd.Flags().Changed("shared") || cmd.Flags().Changed("deletion-protected") || cmd.Flags().Changed("expected-errors") || cmd.Flags().Changed("project")
	for _, f := range stringFlags {
		if !cmd.Flags().Changed(f.name) {
			continue
		}
		anyChanged = true
		// Empty strings are refused rather than sent. The generated builder
		// omits them, so they would otherwise travel as an empty PATCH:
		// accepted, 200, nothing changed, and the caller told it worked.
		if f.value == "" {
			return errUsage("--%s cannot be empty", f.name)
		}
	}
	if !anyChanged {
		return errUsage("nothing to configure: pass --name, --description, --domain, --run-instructions, --default-runtime, --project, --response-format, --expected-errors, --self-healing, --deletion-protected, and/or --shared")
	}
	if cmd.Flags().Changed("default-runtime") {
		if err := validateRuntime("default-runtime", FunctionConfigureDefaultRuntime); err != nil {
			return err
		}
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	body, err := BuildFunctionConfigureRequest(cmd)
	if err != nil {
		return err
	}
	// The API reads an empty project as "take it out of every project", so an
	// explicit --project "" is sent; the generated builder would drop it.
	if cmd.Flags().Changed("project") {
		body.Project = &FunctionConfigureProject
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionMetadataUpdateParams{}
	resp, err := client.Client().FunctionMetadataUpdateWithResponse(ctx, functionID, params, *body)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return functionDone("Configured", resp.JSON200)
}

func runFunctionRollback(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	body, err := BuildFunctionRollbackRequest(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionRollbackParams{}
	resp, err := client.Client().FunctionRollbackWithResponse(ctx, functionID, params, *body)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	if resp.JSON200 == nil {
		return render(resp.JSON200)
	}
	return renderDone(fmt.Sprintf("Rolled back function %s to %s", resp.JSON200.FunctionId, versionLabel(resp.JSON200.LatestVersion)), resp.JSON200)
}

// runFunctionHealth reports on the runtime functions execute in: which Python
// it is, what is installed, and whether it is reachable at all. Not generated —
// a GET has no request body, which is all the generator reads.
func runFunctionHealth(cmd *cobra.Command, args []string) error {
	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionRuntimeHealthParams{}
	resp, err := client.Client().FunctionRuntimeHealthWithResponse(ctx, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return render(resp.JSON200)
}

func runFunctionDelete(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	confirmed, err := ConfirmAction("function", functionID)
	if err != nil {
		return err
	}
	if !confirmed {
		return PrintResult("Cancelled.", map[string]any{"cancelled": true})
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionDeleteParams{}
	resp, err := client.Client().FunctionDeleteWithResponse(ctx, functionID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	// Clear current function only if it matches the deleted function
	configDir, _ := config.Dir()
	if configDir != "" {
		data, _ := os.ReadFile(filepath.Join(configDir, config.CurrentFunctionFile))
		if strings.TrimSpace(string(data)) == functionID {
			_ = clearCurrentFunction()
		}
	}

	return printDone("Deleted function "+functionID, map[string]any{
		"id":     functionID,
		"status": "deleted",
	}, "notte functions list")
}

func runFunctionRun(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	// key=value pairs override the JSON variables if there's a conflict
	variables, err := parseVariables(functionRunVariablesJSON, functionRunVariables)
	if err != nil {
		return err
	}

	if functionRunRuntime != "" {
		if err := validateRuntime("runtime", functionRunRuntime); err != nil {
			return err
		}
	}
	return startAndWaitFunction(cmd, client, variables)
}

func runFunctionRuns(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	page, err := getPageFlag(cmd)
	if err != nil {
		return err
	}
	pageSize, err := getPageSizeFlag(cmd)
	if err != nil {
		return err
	}
	params := &api.ListFunctionRunsByFunctionIdParams{
		Page:     page,
		PageSize: pageSize,
	}
	// Runs default to the full history: "active" here means still executing, so
	// filtering by it would make run history permanently empty.
	params.OnlyActive = resolveOnlyActive(cmd, flagRunning, false)
	resp, err := client.Client().ListFunctionRunsByFunctionIdWithResponse(ctx, functionID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	var items []api.FunctionRunListItemResponse
	if resp.JSON200 != nil {
		items = resp.JSON200.Items
	}
	if printed, err := PrintListOrEmpty(items, "No function runs", "notte functions run --function-id "+functionID); err != nil {
		return err
	} else if printed {
		return nil
	}

	if err := render(items); err != nil {
		return err
	}
	noteNextPage(cmd, resp.JSON200 != nil && resp.JSON200.HasNext)
	return nil
}

func runFunctionFork(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionForkParams{}
	resp, err := client.Client().FunctionForkWithResponse(ctx, functionID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	if resp.JSON200 == nil {
		return render(resp.JSON200)
	}
	return renderDone(fmt.Sprintf("Forked function %s into %s", functionID, resp.JSON200.FunctionId), resp.JSON200)
}

func runFunctionRunStop(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionRunStopParams{}
	resp, err := client.Client().FunctionRunStopWithResponse(ctx, functionID, functionRunID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return renderDone("Stopped run "+functionRunID, resp.JSON200)
}

func runFunctionRunMetadata(cmd *cobra.Command, args []string) error {
	if wait, _ := cmd.Flags().GetBool("wait"); wait {
		return runFunctionRunWait(cmd, args)
	}
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionRunGetMetadataParams{}
	resp, err := client.Client().FunctionRunGetMetadataWithResponse(ctx, functionID, functionRunID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return render(resp.JSON200)
}

func runFunctionRunMetadataUpdate(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	metadataPayload, err := readJSONInput(cmd, functionMetadataJSON, "data")
	if err != nil {
		return err
	}

	// Parse the JSON metadata
	var metadata api.FunctionRunUpdateMetadataJSONRequestBody
	if err := json.Unmarshal(metadataPayload, &metadata); err != nil {
		return fmt.Errorf("failed to parse JSON metadata: %w", err)
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionRunUpdateMetadataParams{}
	resp, err := client.Client().FunctionRunUpdateMetadataWithResponse(ctx, functionID, functionRunID, params, metadata)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return renderDone("Updated run "+functionRunID, resp.JSON200)
}

func runFunctionSchedule(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	body, err := BuildFunctionScheduleSetRequest(cmd)
	if err != nil {
		return err
	}
	// Supplied here rather than generated: `variables` is required by the
	// schema and is a free-form object, which no flag can express, so it is
	// skipped in the generator (see CommandSkippedFields) and defaulted to the
	// empty map the API expects.
	emptyVars := make(map[string]interface{})
	body.Variables = &emptyVars

	params := &api.FunctionScheduleSetParams{}
	resp, err := client.Client().FunctionScheduleSetWithResponse(ctx, functionID, params, *body)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return printDone(fmt.Sprintf("Scheduled function %s: %s", functionID, FunctionScheduleSetCron), map[string]any{
		"id":   functionID,
		"cron": FunctionScheduleSetCron,
	}, "notte functions schedules list --function-id "+functionID)
}

func runFunctionUnschedule(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.FunctionScheduleDeleteParams{}
	resp, err := client.Client().FunctionScheduleDeleteWithResponse(ctx, functionID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return printDone("Removed the schedule of function "+functionID, map[string]any{
		"id":     functionID,
		"status": "unscheduled",
	}, "notte functions schedules list --function-id "+functionID)
}

func functionSecretsNamespace() api.SecretNamespace {
	return api.FunctionEnv
}

func runFunctionSecretsList(cmd *cobra.Command, args []string) error {
	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	namespace := functionSecretsNamespace()
	params := &api.ListSecretsParams{Namespace: &namespace}
	resp, err := client.Client().ListSecretsWithResponse(ctx, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	var items []api.SecretMetadata
	if resp.JSON200 != nil {
		items = resp.JSON200.Items
	}
	if printed, err := PrintListOrEmpty(items, "No secrets", "notte functions secrets set <name> <value>"); err != nil {
		return err
	} else if printed {
		return nil
	}

	return render(items)
}

func runFunctionSecretsGet(cmd *cobra.Command, args []string) error {
	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.GetSecretParams{Namespace: functionSecretsNamespace()}
	resp, err := client.Client().GetSecretWithResponse(ctx, args[0], params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return render(resp.JSON200)
}

func runFunctionSecretsSet(cmd *cobra.Command, args []string) error {
	value := functionSecretValue
	if len(args) == 2 {
		value = args[1]
	}
	if value == "" && !cmd.Flags().Changed("value") {
		return errUsage("secret value required: pass it as an argument or with --value")
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	body := api.StoreSecretJSONRequestBody{
		Name:      args[0],
		Namespace: functionSecretsNamespace(),
		Value:     value,
	}
	params := &api.StoreSecretParams{}
	resp, err := client.Client().StoreSecretWithResponse(ctx, params, body)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return renderDone("Saved secret "+args[0], resp.JSON201)
}

func runFunctionSecretsDelete(cmd *cobra.Command, args []string) error {
	secretID := args[0]

	confirmed, err := ConfirmAction("function environment secret", secretID)
	if err != nil {
		return err
	}
	if !confirmed {
		return PrintResult("Cancelled.", map[string]any{"cancelled": true})
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	params := &api.DeleteSecretParams{}
	resp, err := client.Client().DeleteSecretWithResponse(ctx, secretID, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return printDone("Deleted secret "+secretID, map[string]any{
		"id":     secretID,
		"status": "deleted",
	}, "notte functions secrets list")
}
