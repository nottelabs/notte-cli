package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/testutil"
)

// startTailnetSession runs `sessions start` with the given tailnet flags and
// returns the proxies sent to the API.
func startTailnetSession(t *testing.T, args ...string) []map[string]string {
	t.Helper()
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")
	setupSessionFileTest(t)
	server := testutil.NewMockServer()
	t.Cleanup(server.Close)
	env.SetEnv("NOTTE_API_URL", server.URL())
	server.AddResponse("/sessions/start", 200, `{"session_id":"sess_1","status":"ACTIVE","created_at":"2020-01-01T00:00:00Z","last_accessed_at":"2020-01-01T00:00:00Z","timeout_minutes":5}`)

	cmd := &cobra.Command{}
	cmd.Flags().StringVar(&sessionsStartProxyTailClientID, "proxy-tailnet-client-id", "", "")
	cmd.Flags().StringVar(&sessionsStartProxyTailClientSecret, "proxy-tailnet-client-secret", "", "")
	cmd.Flags().StringVar(&sessionsStartProxyTailExitNode, "proxy-tailnet-exit-node", "", "")
	cmd.SetContext(context.Background())
	if err := cmd.Flags().Parse(args); err != nil {
		t.Fatal(err)
	}

	if _, err := runCaptured(t, func() error { return runSessionsStart(cmd, nil) }); err != nil {
		t.Fatalf("runSessionsStart() error = %v", err)
	}
	reqs := server.Requests("/sessions/start")
	if len(reqs) != 1 {
		t.Fatalf("got %d start requests", len(reqs))
	}
	var body struct {
		Proxies []map[string]string `json:"proxies"`
	}
	if err := json.Unmarshal([]byte(reqs[0].Body), &body); err != nil {
		t.Fatalf("bad request body %q: %v", reqs[0].Body, err)
	}
	return body.Proxies
}

func TestSessionsStart_TailnetExitNode(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want map[string]string
	}{
		{
			// No credentials: the API uses the workspace's Tailscale connection.
			name: "exit node alone",
			args: []string{"--proxy-tailnet-exit-node", "nABC123CNTRL"},
			want: map[string]string{"type": "tailnet", "exit_node": "nABC123CNTRL"},
		},
		{
			name: "exit node with client",
			args: []string{"--proxy-tailnet-exit-node", "100.64.0.1", "--proxy-tailnet-client-id", "client-1", "--proxy-tailnet-client-secret", "s3cret"},
			want: map[string]string{"type": "tailnet", "exit_node": "100.64.0.1", "oauth_client_id": "client-1", "oauth_client_secret": "s3cret"},
		},
		{
			name: "client without exit node",
			args: []string{"--proxy-tailnet-client-id", "client-1", "--proxy-tailnet-client-secret", "s3cret"},
			want: map[string]string{"type": "tailnet", "oauth_client_id": "client-1", "oauth_client_secret": "s3cret"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxies := startTailnetSession(t, tc.args...)
			if len(proxies) != 1 || fmt.Sprint(proxies[0]) != fmt.Sprint(tc.want) {
				t.Errorf("proxies = %v, want [%v]", proxies, tc.want)
			}
		})
	}
}

func TestSessionsStart_TailnetExitNodeConflicts(t *testing.T) {
	newCmd := func(args ...string) *cobra.Command {
		cmd := &cobra.Command{}
		cmd.Flags().Bool("proxy", false, "")
		cmd.Flags().String("proxy-country", "", "")
		cmd.Flags().String("proxy-tailnet-client-id", "", "")
		cmd.Flags().String("proxy-tailnet-exit-node", "", "")
		cmd.Flags().String("tunnel", "", "")
		if err := cmd.Flags().Parse(args); err != nil {
			t.Fatal(err)
		}
		return cmd
	}

	// The client ID and exit node configure the same tailnet proxy.
	if err := validateSessionStartProxyFlags(newCmd("--proxy-tailnet-client-id=c", "--proxy-tailnet-exit-node=n")); err != nil {
		t.Errorf("client ID with exit node: got %v", err)
	}
	for _, args := range [][]string{
		{"--proxy", "--proxy-tailnet-exit-node=n"},
		{"--proxy-country=us", "--proxy-tailnet-exit-node=n"},
		{"--tunnel=home-mac", "--proxy-tailnet-exit-node=n"},
	} {
		err := validateSessionStartProxyFlags(newCmd(args...))
		if err == nil || !strings.Contains(err.Error(), "--proxy-tailnet-exit-node") {
			t.Errorf("%v: got %v", args, err)
		}
	}
}
