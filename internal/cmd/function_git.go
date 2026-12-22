package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	apierrors "github.com/nottelabs/notte-cli/internal/errors"
	"github.com/nottelabs/notte-cli/internal/output"
)

var (
	functionPullRequestFile  string
	functionPullRequestTitle string
	functionPullRequestBody  string
)

var functionsGitCmd = &cobra.Command{
	Use:   "git",
	Short: "Show the function's link to a GitHub repository",
	Long: "Show whether the function is a file of a linked GitHub repository.\n\n" +
		"For a linked function this prints the repository, the file, the production branch, " +
		"whether the live version came from a deployment of the repository, and the previews of its open pull requests.\n\n" +
		"Change a linked function with `notte functions pull-request`, and one that is not linked with `notte functions update`.",
	Args: cobra.NoArgs,
	RunE: runFunctionGit,
}

var functionsPullRequestCmd = &cobra.Command{
	Use:   "pull-request",
	Short: "Propose new code for a GitHub-linked function as a pull request",
	Long: "Open a pull request with new code for a function that is linked to a GitHub repository, " +
		"or update the pull request already open for it.\n\n" +
		"Use this instead of `notte functions update` when the function is linked: " +
		"the change is proposed as a pull request rather than deployed. " +
		"The pull request gets a preview version of the function, so the change can be run before it is merged " +
		"with `notte functions run --version <version>`. " +
		"`notte functions git` lists the open previews and their versions.\n\n" +
		"A function that is not linked is refused: deploy its code with `notte functions update`.",
	Example: `  # Propose the file as the function's new code
  notte functions pull-request --file workflow.py

  # With a title and a description for the pull request
  notte functions pull-request --file workflow.py --title "Handle empty results" --body "Returns [] instead of raising."`,
	Args: cobra.NoArgs,
	RunE: runFunctionPullRequest,
}

func init() {
	functionsCmd.AddCommand(functionsGitCmd)
	functionsCmd.AddCommand(functionsPullRequestCmd)

	functionsGitCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")

	functionsPullRequestCmd.Flags().StringVar(&functionID, "function-id", "", "Function ID (uses current function if not specified)")
	functionsPullRequestCmd.Flags().StringVar(&functionPullRequestFile, "file", "", "Path to the function file to propose (required)")
	_ = functionsPullRequestCmd.MarkFlagRequired("file")
	functionsPullRequestCmd.Flags().StringVar(&functionPullRequestTitle, "title", "", "Pull request title")
	functionsPullRequestCmd.Flags().StringVar(&functionPullRequestBody, "body", "", "Pull request description")
}

func runFunctionGit(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	status, resp, raw, err := client.FunctionGit(ctx, functionID)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	if err := handleFunctionGitResponse(resp, raw, nil); err != nil {
		return err
	}

	text := textFormatter()
	if text == nil {
		return printAPIJSON(raw)
	}
	return viewFunctionGit(text, functionID, status)
}

func runFunctionPullRequest(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}
	if functionPullRequestFile == "" {
		return errUsage("--file is required")
	}
	code, err := os.ReadFile(functionPullRequestFile)
	if err != nil {
		return fmt.Errorf("failed to open file: %w", err)
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	pullRequest, resp, raw, err := client.FunctionGitPullRequest(ctx, functionID, api.FunctionGitPullRequestRequest{
		Code:  string(code),
		Title: functionPullRequestTitle,
		Body:  functionPullRequestBody,
	})
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	if err := handleFunctionGitResponse(resp, raw, functionPullRequestStatusHints); err != nil {
		return err
	}

	text := textFormatter()
	if text == nil {
		return printAPIJSON(raw)
	}
	return viewFunctionPullRequest(text, functionID, pullRequest)
}

// printAPIJSON prints a response body as the API sent it. The git endpoints
// are decoded by hand-written types, so passing the body through keeps any
// field the API adds later in the JSON output.
func printAPIJSON(raw []byte) error {
	return GetFormatter().Print(json.RawMessage(raw))
}

// The refusals of the git endpoints that call for a specific next step, by
// the class the API names in the X-Error-Class header.
var functionGitClassHints = map[string]string{
	"FunctionNotLinked":                 "this function is not linked to a GitHub repository; deploy the change with `notte functions update --file <path>` instead",
	"FunctionGitNoChange":               "the file is identical to the function's code on the base branch, so there is nothing to propose",
	"FunctionGitHealBranchInUse":        "this function's pull request branch has commits or a pull request that Notte did not make; merge them, or close that pull request and delete the branch, then retry",
	"FunctionGitPullRequestBaseChanged": "the pull request open for this function targets another base branch; merge or close it, then retry",
	"FunctionGitPullRequestConflict":    "usually another request for this function was writing its pull request at the same time; retry first, and change the pull request on GitHub only if this repeats",
}

// functionPullRequestRateLimitWindow is how long the API counts a function's
// pull requests for its rate limit. The API sends no Retry-After with that
// refusal, so the window is the longest a caller may have to wait.
const functionPullRequestRateLimitWindow = time.Hour

// functionPullRequestStatusHints explain the refusals of a pull request that
// carry no class of their own, by status.
var functionPullRequestStatusHints = map[int]string{
	http.StatusTooManyRequests:    "too many pull requests for this function in the last hour",
	http.StatusServiceUnavailable: "GitHub linking is not configured on this server, or the service is temporarily unavailable",
}

// handleFunctionGitResponse is HandleAPIResponse for the git endpoints: it
// keeps the API's message and adds what to do about the refusals a caller is
// likely to meet, by error class first and then by status. The error keeps
// its type, so exit codes are unchanged.
func handleFunctionGitResponse(resp *http.Response, body []byte, statusHints map[int]string) error {
	err := HandleAPIResponse(resp, body)
	if err == nil {
		return nil
	}
	class := resp.Header.Get(errorClassHeader)
	hint := functionGitClassHints[class]
	if hint == "" {
		class, hint = "", statusHints[resp.StatusCode]
	}
	if hint == "" {
		return err
	}
	switch e := err.(type) {
	case *apierrors.APIError:
		hinted := *e
		hinted.Message = withHint(e.Message, hint)
		if class != "" {
			hinted.Code = class
		}
		return &hinted
	case *apierrors.RateLimitError:
		// Its own text already ends with when to retry, in parentheses.
		// Only a pull request reaches here (the status read has no status
		// hints), and without a Retry-After that is the whole window rather
		// than the generic minute.
		hinted := *e
		if resp.Header.Get("Retry-After") == "" {
			hinted.RetryAfter = functionPullRequestRateLimitWindow
		}
		hinted.Message = hint
		if e.Message != "" {
			hinted.Message += " - " + e.Message
		}
		return &hinted
	}
	return err
}

// withHint ends an API message with the CLI's advice.
func withHint(message, hint string) string {
	if message == "" {
		return hint
	}
	return strings.TrimRight(message, ". ") + " (" + hint + ")"
}

// shortSHA cuts a commit SHA to the seven characters GitHub shows.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func viewFunctionGit(text *output.TextFormatter, id string, status *api.FunctionGitStatus) error {
	status = output.Sanitize(status)
	if status == nil || !status.Linked {
		if err := printDetails(text, "Function "+id, [][2]string{
			{"GitHub", "not linked"},
		}); err != nil {
			return err
		}
		printHint(text, fmt.Sprintf("notte functions update --function-id %s --file <path>", id))
		return nil
	}

	branch := deref(status.ProductionBranch)
	live := versionLabel(status.LatestVersion)
	if sha := shortSHA(deref(status.GitSHA)); sha != "" {
		live = strings.TrimSpace(live + " at " + sha)
	}
	// Drift says only whether the live version came from a deployment of the
	// link, not whether its content matches a branch.
	code := "deployed from the repository"
	if ref := deref(status.GitRef); ref != "" {
		code = "deployed from " + ref
	}
	if status.Drift {
		code = "not deployed from the repository"
	}
	previews := make([]string, 0, len(status.Previews))
	for _, preview := range status.Previews {
		previews = append(previews, fmt.Sprintf("%s  pull request #%d  %s", versionLabel(preview.Version), preview.PRNumber, shortSHA(preview.GitSHA)))
	}
	if len(previews) == 0 {
		previews = append(previews, "none")
	}
	if err := printDetails(text, "Function "+id, [][2]string{
		{"GitHub", "linked"},
		{"Repository", deref(status.RepoFullName)},
		{"File", deref(status.GitPath)},
		{"Production branch", branch},
		{"Live version", live},
		{"Live code", code},
		{"Previews", strings.Join(previews, "\n")},
	}); err != nil {
		return err
	}
	printHint(text, fmt.Sprintf("notte functions pull-request --function-id %s --file <path>", id))
	return nil
}

func viewFunctionPullRequest(text *output.TextFormatter, id string, pullRequest *api.FunctionGitPullRequest) error {
	pullRequest = output.Sanitize(pullRequest)
	verb := "Updated"
	if pullRequest.Created {
		verb = "Opened"
	}
	if _, err := fmt.Fprintf(text.Writer, "%s pull request #%d for function %s\n", verb, pullRequest.Number, id); err != nil {
		return err
	}
	autoMerge := pullRequest.AutoMerge
	if reason := deref(pullRequest.AutoMergeReason); reason != "" {
		autoMerge = strings.TrimSpace(autoMerge + " (" + reason + ")")
	}
	if err := printDetails(text, "", [][2]string{
		{"URL", pullRequest.URL},
		{"Branch", pullRequest.Branch},
		{"Base", pullRequest.Base},
		{"Commit", shortSHA(pullRequest.HeadSHA)},
		{"Auto-merge", autoMerge},
	}); err != nil {
		return err
	}
	printHint(text, "notte functions git --function-id "+id)
	return nil
}
