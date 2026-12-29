//go:build integration

package integration

import (
	"encoding/json"
	"testing"
)

func TestLaunchPresetsRecommend(t *testing.T) {
	result := runCLI(t, "launch-presets", "recommend", "www.example.com")
	requireSuccess(t, result)
	var preset struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &preset); err != nil {
		t.Fatalf("invalid recommendation: %s (%v)", result.Stdout, err)
	}
	if preset.ID == "" {
		t.Fatalf("no preset ID: %s", result.Stdout)
	}
}

// A real discovery runs dozens of billed sessions on a website, so this test
// starts none: the API refuses the URL, which shows that the command reaches
// it and reports its reason.
func TestLaunchPresetsDiscoverRefusesAURL(t *testing.T) {
	result := runCLI(t, "launch-presets", "discover", "https://www.example.com/path", "--task", "open the page")
	requireFailure(t, result)
	if !containsString(result.Stderr, "domain") {
		t.Fatalf("the API's reason is missing: %s", result.Stderr)
	}
}

func TestLaunchPresetsDiscoveriesAndStatus(t *testing.T) {
	type discovery struct {
		ID     string `json:"id"`
		Host   string `json:"host"`
		Status string `json:"status"`
	}
	listed := runCLI(t, "launch-presets", "discoveries", "--limit", "1")
	requireSuccess(t, listed)
	var items []discovery
	if err := json.Unmarshal([]byte(listed.Stdout), &items); err != nil {
		t.Fatalf("invalid list: %s (%v)", listed.Stdout, err)
	}
	if len(items) > 1 {
		t.Fatalf("--limit 1 returned %d discoveries", len(items))
	}
	for _, item := range items {
		read := runCLI(t, "launch-presets", "status", item.ID)
		requireSuccess(t, read)
		var got discovery
		if err := json.Unmarshal([]byte(read.Stdout), &got); err != nil || got.ID != item.ID || got.Host != item.Host || got.Status == "" {
			t.Fatalf("status of %s: %s (%v)", item.ID, read.Stdout, err)
		}
	}

	missing := runCLI(t, "launch-presets", "wait", "00000000-0000-4000-8000-000000000000", "--wait-timeout", "30s")
	requireFailure(t, missing)
	if !containsString(missing.Stderr, `"code":"not_found"`) || containsString(missing.Stderr, "continues") {
		t.Fatalf("a discovery that does not exist: %s", missing.Stderr)
	}
}
