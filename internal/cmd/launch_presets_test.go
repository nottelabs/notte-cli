package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/testutil"
)

const (
	discoveryIDTest = "0b6c3c52-6a4e-4c5b-9a53-0d8b2f5d5f11"
	presetIDTest    = "lp_0123456789abcdef01234567"
	discoveriesPath = "/launch-presets/discoveries"
)

func discoveryJSON(status, preset string) string {
	return `{"id":"` + discoveryIDTest + `","host":"www.example.com","task":null,"status":"` + status + `","step":"done",` +
		`"summary":"Finished.","preset_id":` + preset + `,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:10:00Z"}`
}

// launchPresetServer serves the API and gives the commands their own flags.
func launchPresetServer(t *testing.T, format string) *testutil.MockServer {
	t.Helper()
	env := testutil.SetupTestEnv(t)
	env.SetEnv("NOTTE_API_KEY", "test-key")
	server := testutil.NewMockServer()
	t.Cleanup(server.Close)
	env.SetEnv("NOTTE_API_URL", server.URL())
	origFormat, origTask, origLimit := outputFormat, launchPresetTask, launchPresetLimit
	outputFormat = format
	t.Cleanup(func() { outputFormat, launchPresetTask, launchPresetLimit = origFormat, origTask, origLimit })
	return server
}

func launchPresetCommand(t *testing.T, flags map[string]string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.Flags().StringVar(&launchPresetTask, "task", "", "")
	cmd.Flags().IntVar(&launchPresetLimit, "limit", 0, "")
	for name, value := range flags {
		if err := cmd.Flags().Set(name, value); err != nil {
			t.Fatal(err)
		}
	}
	return cmd
}

func TestLaunchPresetsRecommend(t *testing.T) {
	server := launchPresetServer(t, "text")
	server.AddResponse("/launch-presets/recommend", 200, `{"id":"`+presetIDTest+`"}`)
	stdout, _ := testutil.CaptureOutput(func() {
		if err := runLaunchPresetsRecommend(launchPresetCommand(t, nil), []string{"www.example.com"}); err != nil {
			t.Fatal(err)
		}
	})
	if got := sentBody(t, server, "/launch-presets/recommend", "POST")["domain"]; got != "www.example.com" {
		t.Errorf("domain = %v", got)
	}
	if !strings.Contains(stdout, "Next: notte sessions start --preset-id "+presetIDTest) {
		t.Errorf("no session start hint in %q", stdout)
	}
}

func TestLaunchPresetsDiscover(t *testing.T) {
	for name, tc := range map[string]struct {
		flags  map[string]string
		status string
		body   string
		hint   string
		billed bool
	}{
		"new":             {nil, "queued", `{"domain":"www.example.com"}`, "notte launch-presets wait " + discoveryIDTest, true},
		"with a task":     {map[string]string{"task": "find a lamp"}, "queued", `{"domain":"www.example.com","task":"find a lamp"}`, "notte launch-presets wait " + discoveryIDTest, true},
		"a recent result": {nil, "succeeded", `{"domain":"www.example.com"}`, "notte launch-presets status " + discoveryIDTest, false},
	} {
		t.Run(name, func(t *testing.T) {
			server := launchPresetServer(t, "text")
			server.AddResponse(discoveriesPath, 202, `{"id":"`+discoveryIDTest+`","status":"`+tc.status+`"}`)
			stdout, _ := testutil.CaptureOutput(func() {
				if err := runLaunchPresetsDiscover(launchPresetCommand(t, tc.flags), []string{"www.example.com"}); err != nil {
					t.Fatal(err)
				}
			})
			if got := mustJSON(t, sentBody(t, server, discoveriesPath, "POST")); got != tc.body {
				t.Errorf("body = %s, want %s", got, tc.body)
			}
			if !strings.Contains(stdout, "Next: "+tc.hint) {
				t.Errorf("no %q hint in %q", tc.hint, stdout)
			}
			if got := strings.Contains(stdout, "billed to your workspace"); got != tc.billed {
				t.Errorf("billing note = %t, want %t: %q", got, tc.billed, stdout)
			}
		})
	}
}

func TestLaunchPresetsUsageErrorsSendNothing(t *testing.T) {
	server := launchPresetServer(t, "text")
	for name, run := range map[string]func() error{
		"empty task": func() error {
			return runLaunchPresetsDiscover(launchPresetCommand(t, map[string]string{"task": " "}), []string{"www.example.com"})
		},
		"limit": func() error {
			return runLaunchPresetsDiscoveries(launchPresetCommand(t, map[string]string{"limit": "0"}), nil)
		},
		"bad ID":  func() error { return discoveryIDArg(launchPresetsStatusCmd, []string{"nope"}) },
		"no args": func() error { return launchPresetsDiscoverCmd.Args(launchPresetsDiscoverCmd, nil) },
	} {
		err := run()
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if _, exit := classifyError(err); exit != ExitUsage {
			t.Errorf("%s: exit %d for %v, want %d", name, exit, err, ExitUsage)
		}
	}
	if n := len(server.AllRequests()); n != 0 {
		t.Errorf("%d paths were requested", n)
	}
}

func TestLaunchPresetsDiscoveries(t *testing.T) {
	server := launchPresetServer(t, "text")
	server.AddResponse(discoveriesPath, 200, "["+discoveryJSON("succeeded", `"`+presetIDTest+`"`)+","+discoveryJSON("no_improvement", "null")+"]")
	stdout, _ := testutil.CaptureOutput(func() {
		if err := runLaunchPresetsDiscoveries(launchPresetCommand(t, map[string]string{"limit": "2"}), nil); err != nil {
			t.Fatal(err)
		}
	})
	if got := server.Requests(discoveriesPath)[0].Query; got != "limit=2" {
		t.Errorf("query = %q", got)
	}
	for _, want := range []string{"DISCOVERY (2)", presetIDTest, "no improvement", "www.example.com"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("no %q in %q", want, stdout)
		}
	}
}

// wait keeps reading until the discovery ends, prints one JSON document on
// stdout, and fails for a discovery that failed or a status it does not know.
func TestLaunchPresetsWait(t *testing.T) {
	for name, tc := range map[string]struct {
		statuses []string
		wantErr  string
		printed  bool
	}{
		"succeeded":      {[]string{"queued", "running", "running", "succeeded"}, "", true},
		"no improvement": {[]string{"running", "no_improvement"}, "", true},
		"failed":         {[]string{"running", "failed"}, "discovery " + discoveryIDTest + " failed", true},
		"unknown status": {[]string{"paused"}, `unrecognized discovery status "paused"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			launchPresetServer(t, "json")
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != discoveriesPath+"/"+discoveryIDTest {
					t.Errorf("path = %s", r.URL.Path)
				}
				status := tc.statuses[min(int(reads.Add(1)), len(tc.statuses))-1]
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(discoveryJSON(status, "null")))
			}))
			defer server.Close()
			t.Setenv("NOTTE_API_URL", server.URL)
			client, err := GetClient()
			if err != nil {
				t.Fatal(err)
			}
			stdout, _ := testutil.CaptureOutput(func() {
				err = waitDiscovery(context.Background(), launchPresetCommand(t, nil), client, discoveryIDTest, time.Millisecond)
			})
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
			if got := int(reads.Load()); got != len(tc.statuses) {
				t.Errorf("%d reads, want %d", got, len(tc.statuses))
			}
			if tc.printed != json.Valid([]byte(stdout)) {
				t.Errorf("stdout = %q", stdout)
			}
		})
	}
}

func TestLaunchPresetsWaitTimeoutSaysHowToResume(t *testing.T) {
	server := launchPresetServer(t, "json")
	server.AddResponse(discoveriesPath+"/"+discoveryIDTest, 200, discoveryJSON("running", "null"))
	client, err := GetClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _ = testutil.CaptureOutput(func() {
		err = waitDiscovery(ctx, launchPresetCommand(t, nil), client, discoveryIDTest, time.Minute)
	})
	if err == nil || !strings.Contains(err.Error(), "notte launch-presets wait "+discoveryIDTest) {
		t.Errorf("err = %v", err)
	}
}

func TestLaunchPresetsWaitForAMissingDiscovery(t *testing.T) {
	server := launchPresetServer(t, "json")
	server.AddResponse(discoveriesPath+"/"+discoveryIDTest, 404, `{"detail":"Launch preset discovery not found."}`)
	client, err := GetClient()
	if err != nil {
		t.Fatal(err)
	}
	err = waitDiscovery(context.Background(), launchPresetCommand(t, nil), client, discoveryIDTest, time.Millisecond)
	if err == nil || strings.Contains(err.Error(), "continues") {
		t.Fatalf("err = %v", err)
	}
	if _, exit := classifyError(err); exit != ExitNotFound {
		t.Errorf("exit %d, want %d", exit, ExitNotFound)
	}
}

// The sessions of a discovery cost money: the help has to say so.
func TestLaunchPresetsDiscoverHelpSaysItIsBilled(t *testing.T) {
	for _, text := range []string{launchPresetsCmd.Long, launchPresetsDiscoverCmd.Short, launchPresetsDiscoverCmd.Long} {
		if !strings.Contains(strings.Join(strings.Fields(text), " "), "billed") {
			t.Errorf("no billing note in %q", text)
		}
	}
}
