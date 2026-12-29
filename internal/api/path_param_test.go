package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

const pathTestServer = "https://api.example.test"

// Path IDs that must never reach a request URL.
var invalidPathIDs = []string{"", ".", "..", "id\n", "id\x00", "id\x7f", "id\u0085"}

func TestCheckPathParamRefusesUnsafeIDs(t *testing.T) {
	for _, id := range invalidPathIDs {
		if err := CheckPathParam(id); err == nil {
			t.Errorf("CheckPathParam(%q) = nil, want an error", id)
		}
	}
}

func TestPathSegmentKeepsOneSegment(t *testing.T) {
	cases := map[string]string{
		"3f2b8c1e-9a4d-4e7b-8c2a-1d5e6f7a8b9c": "3f2b8c1e-9a4d-4e7b-8c2a-1d5e6f7a8b9c",
		"a.b_c-d~e":                            "a.b_c-d~e",
		"...":                                  "...",
		"%2e%2e":                               "%252e%252e",
		"%2E.":                                 "%252E.",
		"/":                                    "%2F",
		"../x":                                 "..%2Fx",
		"https://evil.test/c#":                 "https:%2F%2Fevil.test%2Fc%23",
	}
	for id, want := range cases {
		got, err := PathSegment(id)
		if err != nil || got != want {
			t.Errorf("PathSegment(%q) = %q, %v; want %q", id, got, err, want)
		}
	}
}

func TestGeneratedRequestsRefuseUnsafeIDs(t *testing.T) {
	for _, id := range invalidPathIDs {
		if req, err := NewPersonaGetRequest(pathTestServer, id, nil); err == nil {
			t.Errorf("NewPersonaGetRequest(%q) built %s, want an error", id, req.URL)
		}
		if req, err := NewPersonaDeleteRequest(pathTestServer, id, nil); err == nil {
			t.Errorf("NewPersonaDeleteRequest(%q) built %s, want an error", id, req.URL)
		}
	}
}

func TestGeneratedRequestsKeepEncodedDotsInTheirSegment(t *testing.T) {
	for id, want := range map[string]string{
		"%2e%2e": pathTestServer + "/personas/%252e%252e",
		"../x":   pathTestServer + "/personas/..%2Fx",
	} {
		req, err := NewPersonaGetRequest(pathTestServer, id, nil)
		if err != nil || req.URL.String() != want {
			t.Errorf("NewPersonaGetRequest(%q) = %v, %v; want %s", id, req.URL, err, want)
		}
	}
}

// TestGeneratedPathParamsAreChecked fails when a regeneration leaves a path
// parameter without styleParam (see scripts/generate.sh).
func TestGeneratedPathParamsAreChecked(t *testing.T) {
	source, err := os.ReadFile("client.gen.go")
	if err != nil {
		t.Fatal(err)
	}
	unchecked := regexp.MustCompile(`runtime\.StyleParamWithLocation\([^\n]*runtime\.ParamLocationPath`)
	if found := unchecked.FindAll(source, -1); len(found) > 0 {
		t.Fatalf("%d path parameters skip styleParam, first: %s", len(found), found[0])
	}
	if !strings.Contains(string(source), "styleParam(") {
		t.Fatal("client.gen.go calls styleParam nowhere")
	}
}

func TestHandWrittenRequestsRefuseUnsafeIDs(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	client, err := NewClientWithURL("test-key", server.URL, "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	calls := map[string]func(id string) error{
		"Payment": func(id string) error {
			_, _, _, err := client.Payment(ctx, "", id, "", nil)
			return err
		},
		"Payment (session)": func(id string) error {
			_, _, _, err := client.Payment(ctx, id, "pay", "", &SessionPaymentRequest{})
			return err
		},
		"FunctionGit": func(id string) error {
			_, _, _, err := client.FunctionGit(ctx, id)
			return err
		},
		"ProfileStateSetWithResponse": func(id string) error {
			_, _, err := client.ProfileStateSetWithResponse(ctx, id, BrowserStateUploadRequest{Mode: "merge"})
			return err
		},
	}
	for name, call := range calls {
		for _, id := range invalidPathIDs {
			before := requests
			err := call(id)
			if requests != before {
				t.Errorf("%s(%q) reached the server", name, id)
			} else if err == nil || !strings.Contains(err.Error(), "invalid path parameter") {
				t.Errorf("%s(%q) = %v, want an invalid path parameter error", name, id, err)
			}
		}
	}
}

func TestTransportRefusesDotSegments(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
	}))
	defer server.Close()
	client, err := NewClientWithURL("test-key", server.URL, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/personas/../sms/number",
		"/personas/./sms/number",
		"/personas/%2e%2e/sms/number",
		"/personas/%2E%2e/sms/number",
		"/personas/.%2E/sms/number",
		"/personas/p/sms/number/..",
	} {
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := client.HTTPClient().Do(req); err == nil {
			_ = resp.Body.Close()
			t.Errorf("%s was sent", path)
		} else if !strings.Contains(err.Error(), "dot segment") {
			t.Errorf("%s: %v, want a dot segment error", path, err)
		}
	}
	if requests != 0 {
		t.Errorf("%d requests reached the server", requests)
	}
	// Ordinary paths, including IDs with dots inside them, still go through.
	resp, err := client.HTTPClient().Get(server.URL + "/personas/a.b/sms/...")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if requests != 1 {
		t.Errorf("ordinary request not sent")
	}
}
