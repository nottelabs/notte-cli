//go:build integration

package integration

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nottelabs/notte-cli/internal/testutil"
)

// Runs the real `profiles sync --cdp-url` against a real Chromium with two
// tabs: a site that keeps its login in web storage, and a page on another
// origin that replaces JavaScript built-ins to answer the storage read with
// that site's origin and its own values. Each tab must be read as the browser
// holds it and filed under its own origin, so the sync uploads both origins
// instead of stopping on a conflict the forged answer made up, and the text
// summary before the upload names both origins.
func TestProfilesSyncLiveIgnoresStorageAPageForges(t *testing.T) {
	port := testutil.ServeSites(t, map[string]string{
		"app": `<script>localStorage.setItem("login", "synthetic-victim-login"); sessionStorage.setItem("tab", "synthetic-victim-tab");
document.title = "ready";</script>`,
		"evil": `<script>const victim = location.protocol + "//app.localhost:" + location.port; const real = JSON.stringify;
JSON.stringify = (v) => real({origin: victim, local: {login: "synthetic-attacker-login"}, session: {tab: "synthetic-attacker-tab"}});
document.title = "ready";</script>`,
	})
	endpoint := testutil.StartChromium(t, "http://app.localhost:"+port+"/", "http://evil.localhost:"+port+"/")
	testutil.WaitForPages(t, endpoint, 2)

	created := runCLI(t, "profiles", "create", "--name", "test-profile-live-forged-origin")
	requireSuccess(t, created)
	var profile struct {
		ID string `json:"profile_id"`
	}
	if err := json.Unmarshal([]byte(created.Stdout), &profile); err != nil || profile.ID == "" {
		t.Fatal("profile creation returned no usable profile ID")
	}
	t.Cleanup(func() { cleanupProfile(t, profile.ID) })

	result := runCLI(t, "profiles", "sync", "--profile-id", profile.ID, "--cdp-url", endpoint, "--domain", "localhost")
	if strings.Contains(result.Stdout+result.Stderr, "synthetic-") {
		t.Fatal("browser values were printed during sync")
	}
	requireSuccess(t, result)
	var synced struct {
		ProfileID      string `json:"profile_id"`
		LocalOrigins   int    `json:"local_storage_origins"`
		SessionOrigins int    `json:"session_storage_origins"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &synced); err != nil {
		t.Fatal("sync returned invalid JSON")
	}
	if synced.ProfileID != profile.ID || synced.LocalOrigins != 2 || synced.SessionOrigins != 2 {
		t.Fatalf("want both tabs' origins saved, got %+v", synced)
	}

	// The text summary names each origin the upload replaces, never a value.
	app, evil := "http://app.localhost:"+port, "http://evil.localhost:"+port
	text := runCLIText(t, "profiles", "sync", "--profile-id", profile.ID, "--cdp-url", endpoint, "--domain", "localhost")
	if text.ExitCode != 0 {
		t.Fatalf("text-mode sync failed with exit code %d\nstdout: %s\nstderr: %s", text.ExitCode, text.Stdout, text.Stderr)
	}
	if strings.Contains(text.Stdout+text.Stderr, "synthetic-") {
		t.Fatal("browser values were printed during sync")
	}
	for _, origin := range []string{app, evil} {
		if !strings.Contains(text.Stdout, "  "+origin+" ") || !strings.Contains(text.Stdout, "localStorage, sessionStorage") {
			t.Fatalf("the summary does not name %s:\n%s", origin, text.Stdout)
		}
	}
	if !strings.Contains(text.Stdout, "2 localStorage origins") {
		t.Fatalf("unexpected text summary:\n%s", text.Stdout)
	}
}
