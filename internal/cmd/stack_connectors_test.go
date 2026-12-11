package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nottelabs/notte-cli/internal/connector"
	"github.com/nottelabs/notte-cli/internal/project"
)

// The refusal says which environment is ahead, by how much, and the two ways
// out, naming the file the adoption key goes in.
func TestStaleRefusalNamesTheWayOut(t *testing.T) {
	c := project.Connector{Name: "opentable_restaurants", Dir: "opentable_restaurants"}
	cc := project.ConnectorConfig{Source: "functions/opentable_restaurants/connector.toml"}
	msg := explainPlanError(&connector.StaleError{Slug: "opentable-restaurants", Remote: 9, Known: 3}, c, cc, "staging")
	for _, want := range []string{
		"staging holds revision 9", "knows revision 3", project.LockName,
		"set revision = 9 in functions/opentable_restaurants/connector.toml",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in:\n%s", want, msg)
		}
	}
	central := explainPlanError(&connector.StaleError{Remote: 2}, project.Connector{Name: "x"}, project.ConnectorConfig{}, "dev")
	if !strings.Contains(central, "[connectors.x] in notte.toml") {
		t.Errorf("a central block should be named: %s", central)
	}
}

// A connector the environment already holds is recorded without a write, and
// recording it again changes nothing.
func TestAdoptUnchangedRecordsTheRemoteRevision(t *testing.T) {
	root := t.TempDir()
	lock := &project.Lock{Version: project.LockVersion}
	plan := &connector.Plan{
		Bundle: connector.Bundle{Revision: 24}, BundleSHA256: "b", ContentSHA256: "c",
		Preview: &connector.ImportResult{Action: "no_change"},
	}
	writing := &connector.Plan{Bundle: connector.Bundle{Revision: 5}, Preview: &connector.ImportResult{Action: "update"}}
	conns := []*connPlan{{slug: "bluesky", plan: plan}, {slug: "zillow", plan: writing}}
	if err := adoptUnchanged(conns, lock, "prod", root); err != nil {
		t.Fatal(err)
	}
	st, ok := lock.ConnectorState("bluesky", "prod")
	if !ok || st.Revision != 24 || st.ContentSHA256 != "c" {
		t.Fatalf("bluesky = %+v %v", st, ok)
	}
	if _, ok := lock.ConnectorState("zillow", "prod"); ok {
		t.Fatal("a connector about to be written is recorded when it lands, not before")
	}
	if st.BundleSHA256 != "" {
		t.Fatal("nothing was imported, so no imported bundle digest is known")
	}

	// One this checkout imported at the same revision keeps its digest.
	lock.RecordConnector("bluesky", "prod", project.ConnectorState{Revision: 24, ContentSHA256: "old", BundleSHA256: "imported"})
	if err := adoptUnchanged(conns, lock, "prod", root); err != nil {
		t.Fatal(err)
	}
	if st, _ := lock.ConnectorState("bluesky", "prod"); st.BundleSHA256 != "imported" || st.ContentSHA256 != "c" {
		t.Fatalf("bluesky = %+v", st)
	}
	loaded, err := project.LoadLock(root)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := loaded.ConnectorState("bluesky", "prod"); st.Revision != 24 {
		t.Fatal("the adoption should be saved")
	}
}

func TestDisplayKeepsTheTOMLSpelling(t *testing.T) {
	if got := display("Email & password"); got != `"Email & password"` {
		t.Fatalf("got %s", got)
	}
	if got := display(nil); got != "null" {
		t.Fatalf("got %s", got)
	}
}

// Shared code is found at any depth, a grouping folder's included, but not
// inside a connector, whose own pass already checks it.
func TestSharedDirsFindsSharedCodeAtAnyDepth(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{
		"functions/_shared", "functions/auth/_shared/inner", "functions/auth/bluesky/_private",
		"functions/__pycache__", "functions/auth/__pycache__",
	} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &project.Config{Root: root, Project: project.ProjectSection{FunctionsDir: "functions"}}
	got, err := sharedDirs(cfg, []project.Connector{{Name: "bluesky", Dir: "auth/bluesky"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"functions/_shared", "functions/auth/_shared"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}
