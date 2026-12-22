package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/output"
)

const functionPollInterval = 2 * time.Second

func functionWaitContext(cmd *cobra.Command) (context.Context, context.CancelFunc, error) {
	var timeout time.Duration
	if cmd.Flags().Lookup("wait-timeout") != nil {
		timeout, _ = cmd.Flags().GetDuration("wait-timeout")
	}
	if timeout < 0 {
		return nil, nil, errUsage("--wait-timeout must not be negative")
	}
	if timeout > 0 {
		ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
		return ctx, cancel, nil
	}
	ctx, cancel := context.WithCancel(cmd.Context())
	return ctx, cancel, nil
}

func functionRunHint(id, runID string) string {
	return fmt.Sprintf("notte functions run-metadata --wait --function-id %s --run-id %s", id, runID)
}

func functionWaitError(id, runID string, err error) error {
	return fmt.Errorf("stopped waiting for function run %s: %w; the CLI did not stop the function. Resume with `%s`", runID, err, functionRunHint(id, runID))
}

func startAndWaitFunction(cmd *cobra.Command, client *api.NotteClient, variables map[string]interface{}) error {
	ctx, cancel, err := functionWaitContext(cmd)
	if err != nil {
		return err
	}
	defer cancel()

	runID, result, err := startFunction(ctx, client, functionID, functionRunRuntime, functionRunVersion, variables)
	if err != nil {
		if runID != "" {
			return fmt.Errorf("could not confirm startup of function run %s: %w; it may still be executing. Check it with `%s` before starting another run", runID, err, functionRunHint(functionID, runID))
		}
		return fmt.Errorf("function start request failed: %w; a run may have been created. Check `notte functions runs --function-id %s` before retrying", err, functionID)
	}
	// Older servers can return a complete JSON response directly.
	if result != nil {
		if err := render(result); err != nil {
			return err
		}
		// A failed or rejected run is printed like any other; the exit code
		// says it did not succeed.
		if failed, ok := result.(map[string]any); ok {
			status := failed["status"]
			if status == string(api.GetFunctionRunResponseStatusFailed) || status == string(api.GetFunctionRunResponseStatusRejected) {
				if id, _ := failed["function_run_id"].(string); id != "" {
					runID = id
				}
				runErr := &runFailedError{runID: runID, rejected: status == string(api.GetFunctionRunResponseStatusRejected)}
				if typed, ok := failed["error"].(map[string]any); ok {
					runErr.code, _ = typed["code"].(string)
					runErr.reason, _ = typed["message"].(string)
				}
				return runErr
			}
		}
		return nil
	}
	if functionRunNoWait {
		if text := textFormatter(); text != nil {
			_, _ = fmt.Fprintf(text.Writer, "Started run %s of function %s\n", runID, functionID)
			printHint(text, functionRunHint(functionID, runID))
			return nil
		}
		return render(map[string]any{
			"function_id":     functionID,
			"function_run_id": runID,
			"status":          "active",
		})
	}
	return waitFunction(ctx, client, functionID, runID, functionRunNoStream, functionPollInterval)
}

// The start endpoint redirects to the runner with a pre-created run ID. The
// runner executes independently, but stream:false holds the response until it
// finishes. Request streaming even with --no-stream, wait for HTTP acceptance,
// then close the connection and follow the durable run through metadata GETs.
func startFunction(ctx context.Context, client *api.NotteClient, id, runtime, version string, variables map[string]interface{}) (runID string, result any, err error) {
	ctx, cancel := GetContextWithTimeout(ctx)
	defer cancel()
	requestBody := map[string]any{"workflow_id": id, "variables": variables, "stream": true}
	// Omit the override to inherit the function's saved default runtime.
	if runtime != "" {
		requestBody["runtime"] = runtime
	}
	// Omit the version to run the live one.
	if version != "" {
		requestBody["version"] = version
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(client.BaseURL(), "/")+"/functions/"+url.PathEscape(id)+"/runs/start", bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-notte-api-key", client.APIKey())

	httpClient := *client.HTTPClient()
	httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if err := checkStartRedirect(req, via); err != nil {
			return err
		}
		if value := req.URL.Query().Get("function_run_id"); value != "" && runID == "" {
			runID = value
			// Always stderr: JSON stdout remains a single final response.
			_, _ = fmt.Fprintf(os.Stderr, "Function run %s created. Track it with `%s`.\n", runID, functionRunHint(id, runID))
		}
		return nil
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return runID, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return runID, nil, err
		}
		if err := HandleAPIResponse(resp, body); err != nil {
			return runID, nil, err
		}
		if err := json.Unmarshal(body, &result); err != nil {
			return runID, nil, fmt.Errorf("invalid start response: %w", err)
		}
		if result == nil {
			return runID, nil, errors.New("empty start response")
		}
		return runID, result, nil
	}
	if runID == "" {
		return "", nil, errors.New("server did not provide a function_run_id in its startup redirect")
	}
	contentType := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(contentType, "text/plain") && !strings.HasPrefix(contentType, "text/event-stream") {
		return runID, nil, fmt.Errorf("unexpected runner content type %q", contentType)
	}
	// Do returns after response headers. Do not wait for a log event: a quiet
	// function may not emit one until it finishes, recreating the same timeout.
	// Execution errors and results are retrieved from durable run metadata.
	return runID, nil, nil
}

func runFunctionRunWait(cmd *cobra.Command, args []string) error {
	if err := RequireFunctionID(); err != nil {
		return err
	}
	if functionRunID == "" {
		return errUsage("--run-id is required")
	}
	ctx, cancel, err := functionWaitContext(cmd)
	if err != nil {
		return err
	}
	defer cancel()
	client, err := GetClient()
	if err != nil {
		return err
	}
	noStream, _ := cmd.Flags().GetBool("no-stream")
	return waitFunction(ctx, client, functionID, functionRunID, noStream, functionPollInterval)
}

func waitFunction(ctx context.Context, client *api.NotteClient, id, runID string, noStream bool, interval time.Duration) error {
	logsPrinted := 0
	for {
		requestCtx, cancel := GetContextWithTimeout(ctx)
		resp, err := client.Client().FunctionRunGetMetadataWithResponse(requestCtx, id, runID, &api.FunctionRunGetMetadataParams{})
		cancel()
		if err != nil {
			return functionWaitError(id, runID, err)
		}
		if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
			return functionWaitError(id, runID, err)
		}
		run := resp.JSON200
		if run == nil || run.FunctionRunId != runID || run.FunctionId != id {
			return functionWaitError(id, runID, errors.New("missing or mismatched run metadata"))
		}
		if !noStream && run.Logs != nil {
			for ; logsPrinted < len(*run.Logs); logsPrinted++ {
				// Log lines hold whatever the function printed, page text included.
				_, _ = fmt.Fprintln(os.Stderr, output.StripControls((*run.Logs)[logsPrinted]))
			}
		}
		switch run.Status {
		case api.GetFunctionRunResponseStatusClosed:
			return render(run)
		case api.GetFunctionRunResponseStatusFailed, api.GetFunctionRunResponseStatusRejected:
			// The run is printed like any other; the exit code says it did not
			// succeed. A rejected run ended on one of the function's expected
			// errors.
			if err := render(run); err != nil {
				return err
			}
			runErr := &runFailedError{runID: runID, rejected: run.Status == api.GetFunctionRunResponseStatusRejected}
			if run.Error != nil {
				runErr.code, runErr.reason = run.Error.Code, run.Error.Message
			}
			return runErr
		case api.GetFunctionRunResponseStatusActive:
		default:
			return functionWaitError(id, runID, fmt.Errorf("unrecognized run status %q", run.Status))
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return functionWaitError(id, runID, ctx.Err())
		case <-timer.C:
		}
	}
}

// checkStartRedirect applies the start request's redirect policy, the same one
// the Node SDK uses. net/http copies every header of the original request onto
// each redirect, so x-notte-api-key would otherwise follow the request
// anywhere. Only the first hop of a 307/308 from the API origin, the handoff
// to the function runner, keeps the key. A runner cannot pass it on again,
// even to another path on its own origin.
func checkStartRedirect(req *http.Request, via []*http.Request) error {
	target := req.URL
	if target.Scheme != "https" && (target.Scheme != "http" || !isLoopbackHost(target.Hostname())) {
		return fmt.Errorf("refusing to follow a redirect to an insecure URL: %s://%s", target.Scheme, target.Host)
	}
	if target.User != nil {
		return errors.New("refusing to follow a redirect containing URL credentials")
	}
	if !startRedirectKeepsKey(req, via) {
		req.Header.Del("x-notte-api-key")
	}
	return nil
}

func startRedirectKeepsKey(req *http.Request, via []*http.Request) bool {
	if len(via) != 1 || req.Response == nil {
		return false
	}
	if status := req.Response.StatusCode; status != http.StatusTemporaryRedirect && status != http.StatusPermanentRedirect {
		return false
	}
	from, to := via[0].URL, req.URL
	if from.Scheme == to.Scheme && from.Host == to.Host {
		return true
	}
	if to.Scheme == "https" {
		return true
	}
	// Local development: an http API on loopback may hand off to an http
	// runner on loopback.
	return from.Scheme == "http" && isLoopbackHost(from.Hostname()) && isLoopbackHost(to.Hostname())
}

func isLoopbackHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
