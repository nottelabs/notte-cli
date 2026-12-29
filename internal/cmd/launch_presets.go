package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	apierrors "github.com/nottelabs/notte-cli/internal/errors"
	"github.com/nottelabs/notte-cli/internal/output"
)

// A discovery takes minutes, so it is read less often than a function run.
const discoveryPollInterval = 5 * time.Second

var (
	launchPresetTask        string
	launchPresetLimit       int
	launchPresetWaitTimeout time.Duration
)

var launchPresetsCmd = &cobra.Command{
	Use:   "launch-presets",
	Short: "Find the session settings that suit a website",
	Long: `A launch preset is a reusable ID (lp_...) for the session settings that suit one
website. Pass it to "notte sessions start --preset-id".

"recommend" answers the preset to use for a website right away. "discover" looks
for a better one: it runs test sessions on the website, billed to your workspace.`,
}

var launchPresetsRecommendCmd = &cobra.Command{
	Use:   "recommend <domain>",
	Short: "Get the recommended launch preset for a website",
	Long: `Get the recommended launch preset for a website's exact hostname. A website
without a recommendation gets the default preset, which changes nothing. No
session is started and nothing is billed.`,
	Example: `  notte launch-presets recommend www.example.com
  notte sessions start --preset-id <preset-id>`,
	Args: cobra.ExactArgs(1),
	RunE: runLaunchPresetsRecommend,
}

var launchPresetsDiscoverCmd = &cobra.Command{
	Use:   "discover <domain>",
	Short: "Look for a better launch preset for a website (runs billed test sessions)",
	Long: `Look for a launch preset that works better than the default on a website's exact
hostname.

A discovery runs many test sessions on the website, and those sessions are billed
to your workspace. It runs in the background: this command returns its ID, and
"notte launch-presets wait" waits for the result.

If your workspace has a discovery in progress, or a recent result, for the same
website and task, you get that one and nothing new is billed.`,
	Example: `  notte launch-presets discover www.example.com
  notte launch-presets discover www.example.com --task "search for a lamp and open the first result"
  notte launch-presets wait <discovery-id>`,
	Args: cobra.ExactArgs(1),
	RunE: runLaunchPresetsDiscover,
}

var launchPresetsDiscoveriesCmd = &cobra.Command{
	Use:   "discoveries",
	Short: "List your workspace's discoveries, newest first",
	Args:  cobra.NoArgs,
	RunE:  runLaunchPresetsDiscoveries,
}

var launchPresetsStatusCmd = &cobra.Command{
	Use:   "status <discovery-id>",
	Short: "Show a discovery and, once it succeeded, the preset it found",
	Args:  discoveryIDArg,
	RunE:  runLaunchPresetsStatus,
}

var launchPresetsWaitCmd = &cobra.Command{
	Use:   "wait <discovery-id>",
	Short: "Wait for a discovery to end and show its result",
	Long: `Wait for a discovery to end and show its result. The status is "succeeded" with
a new preset ID, or "no_improvement" when it found no better preset to
recommend. A failed discovery exits with an error.

A discovery can take from a few minutes to an hour. Interrupting this command does
not stop it.`,
	Args: discoveryIDArg,
	RunE: runLaunchPresetsWait,
}

func init() {
	rootCmd.AddCommand(launchPresetsCmd)
	launchPresetsCmd.AddCommand(launchPresetsRecommendCmd, launchPresetsDiscoverCmd, launchPresetsDiscoveriesCmd, launchPresetsStatusCmd, launchPresetsWaitCmd)

	launchPresetsDiscoverCmd.Flags().StringVar(&launchPresetTask, "task", "", "What you will do on the website, in a sentence or two, so the test sessions try it too")
	launchPresetsDiscoveriesCmd.Flags().IntVarP(&launchPresetLimit, "limit", "n", 0, "Maximum number of discoveries to return")
	launchPresetsWaitCmd.Flags().DurationVar(&launchPresetWaitTimeout, "wait-timeout", 0, "Maximum time to wait (e.g. 30m); zero waits until the discovery ends")
}

func discoveryIDArg(cmd *cobra.Command, args []string) error {
	if err := cobra.ExactArgs(1)(cmd, args); err != nil {
		return err
	}
	if _, err := uuid.Parse(args[0]); err != nil {
		return errUsage("discovery ID must be a UUID")
	}
	return nil
}

// presetStartCommand starts a session with a preset.
func presetStartCommand(id string) string { return "notte sessions start --preset-id " + id }

func discoveryWaitCommand(id string) string { return "notte launch-presets wait " + id }

func runLaunchPresetsRecommend(cmd *cobra.Command, args []string) error {
	client, err := GetClient()
	if err != nil {
		return err
	}
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	resp, err := client.Client().RecommendLaunchPresetWithResponse(ctx, &api.RecommendLaunchPresetParams{}, api.LaunchPresetRecommendationRequest{Domain: args[0]})
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}
	if resp.JSON200 == nil || resp.JSON200.Id == "" {
		return errors.New("invalid recommendation response: missing preset ID")
	}
	return render(resp.JSON200)
}

func runLaunchPresetsDiscover(cmd *cobra.Command, args []string) error {
	body := api.LaunchPresetDiscoveryRequest{Domain: args[0]}
	if cmd.Flags().Changed("task") {
		if strings.TrimSpace(launchPresetTask) == "" {
			return errUsage("--task cannot be empty")
		}
		body.Task = &launchPresetTask
	}
	client, err := GetClient()
	if err != nil {
		return err
	}
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	resp, err := client.Client().CreateLaunchPresetDiscoveryWithResponse(ctx, &api.CreateLaunchPresetDiscoveryParams{}, body)
	if err != nil {
		return fmt.Errorf("discovery request failed: %w; one may have started. Check `notte launch-presets discoveries` before retrying", err)
	}
	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}
	if resp.JSON202 == nil {
		return errors.New("invalid discovery response: missing discovery")
	}
	return render(resp.JSON202)
}

func runLaunchPresetsDiscoveries(cmd *cobra.Command, args []string) error {
	params := &api.ListLaunchPresetDiscoveriesParams{}
	if cmd.Flags().Changed("limit") {
		if launchPresetLimit < 1 {
			return errUsage("--limit must be >= 1 (got %d)", launchPresetLimit)
		}
		params.Limit = &launchPresetLimit
	}
	client, err := GetClient()
	if err != nil {
		return err
	}
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	resp, err := client.Client().ListLaunchPresetDiscoveriesWithResponse(ctx, params)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}
	items := deref(resp.JSON200)
	if printed, err := PrintListOrEmpty(items, "No discoveries", "notte launch-presets discover <domain>"); printed || err != nil {
		return err
	}
	return render(items)
}

func runLaunchPresetsStatus(cmd *cobra.Command, args []string) error {
	client, err := GetClient()
	if err != nil {
		return err
	}
	discovery, err := fetchDiscovery(cmd.Context(), client, args[0])
	if err != nil {
		return err
	}
	return render(discovery)
}

func runLaunchPresetsWait(cmd *cobra.Command, args []string) error {
	if launchPresetWaitTimeout < 0 {
		return errUsage("--wait-timeout must not be negative")
	}
	client, err := GetClient()
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if launchPresetWaitTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, launchPresetWaitTimeout)
		defer cancel()
	}
	return waitDiscovery(ctx, cmd, client, args[0], discoveryPollInterval)
}

func fetchDiscovery(ctx context.Context, client *api.NotteClient, id string) (*api.LaunchPresetDiscovery, error) {
	discoveryID, err := uuid.Parse(id)
	if err != nil {
		return nil, errUsage("discovery ID must be a UUID")
	}
	ctx, cancel := GetContextWithTimeout(ctx)
	defer cancel()
	resp, err := client.Client().GetLaunchPresetDiscoveryWithResponse(ctx, discoveryID, &api.GetLaunchPresetDiscoveryParams{})
	if err != nil {
		return nil, fmt.Errorf("API request failed: %w", err)
	}
	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return nil, err
	}
	if resp.JSON200 == nil || resp.JSON200.Id != discoveryID {
		return nil, errors.New("invalid discovery response: missing or mismatched ID")
	}
	return resp.JSON200, nil
}

func waitDiscovery(ctx context.Context, cmd *cobra.Command, client *api.NotteClient, id string, interval time.Duration) error {
	stopped := func(err error) error {
		return fmt.Errorf("stopped waiting for discovery %s: %w; the discovery continues. Resume with `%s`", id, err, discoveryWaitCommand(id))
	}
	last := ""
	for {
		discovery, err := fetchDiscovery(ctx, client, id)
		var apiErr *apierrors.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return err // there is nothing to resume
		}
		if err != nil {
			return stopped(err)
		}
		switch discovery.Status {
		case api.LaunchPresetDiscoveryStatusSucceeded, api.LaunchPresetDiscoveryStatusNoImprovement:
			return render(discovery)
		case api.LaunchPresetDiscoveryStatusFailed:
			// The discovery is printed like any other; the exit code says it
			// did not end with an answer.
			if err := render(discovery); err != nil {
				return err
			}
			return fmt.Errorf("discovery %s failed", id)
		case api.LaunchPresetDiscoveryStatusQueued, api.LaunchPresetDiscoveryStatusRunning:
		default:
			return stopped(fmt.Errorf("unrecognized discovery status %q", discovery.Status))
		}
		// stderr, so that JSON stdout stays one document.
		if status := string(discovery.Status); status != last {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Discovery "+output.StripControls(status))
			last = status
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return stopped(ctx.Err())
		case <-timer.C:
		}
	}
}
