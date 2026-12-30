package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

// fakeEnv answers previews the way ManagedAuthService.import_template does
// for a template it holds at revision `installed` with contents `held`.
type fakeEnv struct {
	installed *int
	held      string // content digest of what is installed
	calls     []int  // revisions previewed
	echo      string // overrides the echoed digest when set
}

func (f *fakeEnv) Preview(_ context.Context, body []byte) (*ImportResult, error) {
	var sent struct {
		Revision     int    `json:"revision"`
		BundleSHA256 string `json:"bundle_sha256"`
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		return nil, err
	}
	f.calls = append(f.calls, sent.Revision)
	if f.installed != nil && *f.installed > sent.Revision {
		// The API refuses a stale revision even in a dry run.
		return nil, &HTTPError{
			Method: "POST", Path: "/managed-auth/templates/import", Status: http.StatusConflict,
			Body: "Cannot import revision over newer revision: stale",
		}
	}
	var generic map[string]any
	_ = json.Unmarshal(body, &generic)
	delete(generic, "bundle_sha256")
	delete(generic, "revision")
	raw, _ := json.Marshal(generic)
	content := string(raw)

	res := &ImportResult{
		Revision: sent.Revision, BundleSHA256: sent.BundleSHA256, TargetStateSHA256: "state", DryRun: true,
		PreviousRevision: f.installed,
	}
	if f.echo != "" {
		res.BundleSHA256 = f.echo
	}
	switch {
	case f.installed == nil:
		res.Action = "create"
	case f.held != content:
		res.Action, res.LoginChanged = "update", true
	case *f.installed != sent.Revision:
		res.Action = "update"
	default:
		res.Action = "no_change"
	}
	return res, nil
}

func contentOf(t *testing.T, b Bundle) string {
	t.Helper()
	body, _, err := b.Body()
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	_ = json.Unmarshal(body, &generic)
	delete(generic, "bundle_sha256")
	delete(generic, "revision")
	raw, _ := json.Marshal(generic)
	return string(raw)
}

func ptr(n int) *int { return &n }

func TestNothingInstalledCreatesAboveTheKnownRevision(t *testing.T) {
	env := &fakeEnv{}
	plan, err := PlanImport(context.Background(), env, testBundle(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Preview.Action != "create" || plan.Bundle.Revision != 1 || !plan.Writes() {
		t.Fatalf("got %s at %d", plan.Preview.Action, plan.Bundle.Revision)
	}
}

// The same contents are never written again, whatever the numbers say: the
// environment's revision is adopted.
func TestSameContentsWriteNothingAndAdoptTheRemoteRevision(t *testing.T) {
	b := testBundle()
	for _, known := range []int{0, 4, 7, 20} {
		env := &fakeEnv{installed: ptr(7), held: contentOf(t, b)}
		plan, err := PlanImport(context.Background(), env, b, known)
		if err != nil {
			t.Fatalf("known %d: %v", known, err)
		}
		if plan.Writes() || plan.Bundle.Revision != 7 {
			t.Fatalf("known %d: got %s at revision %d, want no_change at 7", known, plan.Preview.Action, plan.Bundle.Revision)
		}
	}
}

// An edit to a connector this checkout last deployed goes out as the next
// revision, previewed with exactly the bundle that will be applied.
func TestChangedContentsGoOutAsTheNextRevision(t *testing.T) {
	env := &fakeEnv{installed: ptr(7), held: "something else"}
	plan, err := PlanImport(context.Background(), env, testBundle(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Writes() || plan.Bundle.Revision != 8 || plan.Preview.Revision != 8 {
		t.Fatalf("got %s at %d (previewed %d)", plan.Preview.Action, plan.Bundle.Revision, plan.Preview.Revision)
	}
	if _, digest, _ := plan.Bundle.Body(); digest != plan.BundleSHA256 {
		t.Fatal("the plan must carry the digest of the bundle it previewed")
	}
}

// An environment ahead of this checkout, with other contents, was written
// from somewhere else. Overwriting it would silently undo that change, which
// managed-auth's hand-bumped revisions refused and derived ones must too.
func TestANewerRevisionWithOtherContentsIsRefused(t *testing.T) {
	for _, known := range []int{0, 5, 6} {
		env := &fakeEnv{installed: ptr(7), held: "something else"}
		_, err := PlanImport(context.Background(), env, testBundle(), known)
		var stale *StaleError
		if !errors.As(err, &stale) {
			t.Fatalf("known %d: want a StaleError, got %v", known, err)
		}
		if stale.Remote != 7 || stale.Known != known {
			t.Fatalf("known %d: got %+v", known, stale)
		}
	}
}

// A preview the API calls stale says nothing about contents, so a second one
// asks with a revision it cannot call stale before deciding anything.
func TestAStalePreviewIsAskedAgainBeforeDeciding(t *testing.T) {
	b := testBundle()
	env := &fakeEnv{installed: ptr(30), held: contentOf(t, b)}
	plan, err := PlanImport(context.Background(), env, b, 2)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Writes() || plan.Bundle.Revision != 30 {
		t.Fatalf("got %s at %d", plan.Preview.Action, plan.Bundle.Revision)
	}
	if len(env.calls) != 2 || env.calls[0] != 3 || env.calls[1] != probeRevision {
		t.Fatalf("previewed revisions %v", env.calls)
	}
}

func TestAnEchoOfAnotherDigestIsRefused(t *testing.T) {
	env := &fakeEnv{echo: "0000"}
	if _, err := PlanImport(context.Background(), env, testBundle(), 0); err == nil {
		t.Fatal("a preview of a different bundle must never lead to an apply")
	}
}

func TestOtherRefusalsAreReturnedWhole(t *testing.T) {
	want := &HTTPError{Status: http.StatusUnprocessableEntity, Body: "The login function uses removed notte 1.10 APIs"}
	_, err := PlanImport(context.Background(), previewFunc(func() (*ImportResult, error) { return nil, want }), testBundle(), 0)
	if !errors.Is(err, want) {
		t.Fatalf("got %v", err)
	}
}

type previewFunc func() (*ImportResult, error)

func (f previewFunc) Preview(context.Context, []byte) (*ImportResult, error) { return f() }
