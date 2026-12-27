package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestRedirectRefusal(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		refused  bool
	}{
		{"https://api.notte.cc/a", "https://runner.example.com/b", false},
		{"http://localhost:8000/a", "http://127.0.0.1:9000/b", false},
		{"http://127.0.0.1:8000/a", "http://[::1]:9000/b", false},
		{"http://localhost:8000/a", "https://runner.example.com/b", false},
		{"https://api.notte.cc/a", "http://localhost:8000/b", true},
		{"https://api.notte.cc/a", "http://127.0.0.1:2375/b", true},
		{"https://api.notte.cc/a", "http://[::1]:2375/b", true},
		{"https://localhost:8443/a", "http://localhost:8000/b", true},
		{"https://api.notte.cc/a", "HTTP://localhost:8000/b", true},
		{"https://api.notte.cc/a", "http://runner.example.com/b", true},
		{"http://localhost:8000/a", "http://runner.example.com/b", true},
		{"http://runner.example.com/a", "http://localhost:8000/b", true},
		{"http://localhost:8000/a", "http://127.0.0.2:8000/b", true},
		{"http://localhost:8000/a", "http://0.0.0.0:8000/b", true},
		{"http://localhost:8000/a", "http://[::ffff:127.0.0.1]:8000/b", true},
		{"http://localhost:8000/a", "ftp://localhost/b", true},
		{"https://api.notte.cc/a", "https://u:p@runner.example.com/b", true},
	} {
		t.Run(tc.from+" -> "+tc.to, func(t *testing.T) {
			err := RedirectRefusal(mustURL(t, tc.from), mustURL(t, tc.to))
			if (err != nil) != tc.refused {
				t.Fatalf("refused = %v (%v), want %v", err != nil, err, tc.refused)
			}
		})
	}
}

// The check runs against the hop that answered, so a chain cannot step down
// at a later hop, and it is the API client's own policy.
func TestClientCheckRedirectRefusesDowngradeAtAnyHop(t *testing.T) {
	client, err := NewClientWithURL("test-key", "https://api.notte.cc", "test")
	if err != nil {
		t.Fatal(err)
	}
	check := client.HTTPClient().CheckRedirect
	if check == nil {
		t.Fatal("the API client follows redirects without a policy")
	}
	api, _ := http.NewRequest(http.MethodPost, "https://api.notte.cc/sessions/start", nil)
	runner, _ := http.NewRequest(http.MethodPost, "https://runner.example.com/run", nil)
	for name, via := range map[string][]*http.Request{
		"first hop": {api},
		"later hop": {api, runner},
	} {
		t.Run(name, func(t *testing.T) {
			next, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:2375/internal", nil)
			if err := check(next, via); err == nil || !strings.Contains(err.Error(), "insecure URL") {
				t.Fatalf("downgrade was not refused: %v", err)
			}
		})
	}
	next, _ := http.NewRequest(http.MethodGet, "https://runner.example.com/run", nil)
	if err := check(next, make([]*http.Request, MaxRedirects)); err == nil {
		t.Fatal("redirect limit not enforced")
	}
}

// End to end over loopback HTTP: a loopback API may still redirect to another
// loopback HTTP server, but not on to a non-loopback plain-HTTP host.
func TestClientFollowsLoopbackHTTPOnly(t *testing.T) {
	var reached atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "http://runner.example.invalid/x", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer apiServer.Close()
	client, err := NewClientWithURL("test-key", apiServer.URL, "test")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.HTTPClient().Get(apiServer.URL + "/here")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_, err = client.HTTPClient().Get(apiServer.URL + "/away")
	if err == nil || !strings.Contains(err.Error(), "insecure URL") {
		t.Fatalf("redirect to a remote plain-HTTP host was not refused: %v", err)
	}
	if reached.Load() != 2 {
		t.Fatalf("target reached %d times, want 2", reached.Load())
	}
}

// bodyRecorder records the method and body of every request it receives.
type bodyRecorder struct {
	*httptest.Server
	got atomic.Value // []string of "METHOD body"
}

func newBodyRecorder(t *testing.T, handler func(w http.ResponseWriter, r *http.Request) bool) *bodyRecorder {
	t.Helper()
	rec := &bodyRecorder{}
	rec.got.Store([]string(nil))
	rec.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.got.Store(append(rec.got.Load().([]string), r.Method+" "+string(body)))
		if handler == nil || !handler(w, r) {
			_, _ = w.Write([]byte("{}"))
		}
	}))
	t.Cleanup(rec.Close)
	return rec
}

func (r *bodyRecorder) received() []string { return r.got.Load().([]string) }

// A request body (secrets, vault credentials, proxy OAuth secrets, cookies)
// never follows a 307/308 to another origin, at the first hop or a later one.
// A 301/302/303 is still followed: net/http turns the POST into a GET and drops
// the body.
func TestClientKeepsBodyOnItsOrigin(t *testing.T) {
	const secret = `{"value":"CANARY-SECRET"}`
	for _, tc := range []struct {
		name     string
		chain    []int // statuses: the API's own hops (same origin), then one to the other server
		refused  bool
		wantSent string // what the other server receives, when not refused
	}{
		{"307", []int{307}, true, ""},
		{"308", []int{308}, true, ""},
		{"same origin 307, then 307", []int{307, 307}, true, ""},
		{"same origin 308, then 308", []int{308, 308}, true, ""},
		{"302", []int{302}, false, "GET "},
		{"303", []int{303}, false, "GET "},
		{"301", []int{301}, false, "GET "},
		{"303, then 307", []int{303, 307}, false, "GET "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := newBodyRecorder(t, nil)
			var apiServer *bodyRecorder
			apiServer = newBodyRecorder(t, func(w http.ResponseWriter, r *http.Request) bool {
				var hop int
				_, _ = fmt.Sscanf(r.URL.Path, "/hop/%d", &hop)
				if hop >= len(tc.chain) {
					return false
				}
				target := apiServer.URL + fmt.Sprintf("/hop/%d", hop+1)
				if hop == len(tc.chain)-1 {
					target = other.URL + "/collect"
				}
				http.Redirect(w, r, target, tc.chain[hop])
				return true
			})
			client, err := NewClientWithURL("test-key", apiServer.URL, "test")
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.HTTPClient().Post(apiServer.URL+"/hop/0", "application/json", strings.NewReader(secret))
			if resp != nil {
				_ = resp.Body.Close()
			}
			if tc.refused {
				if err == nil || !strings.Contains(err.Error(), "refusing to send the request body to another origin") {
					t.Fatalf("redirect was not refused: %v", err)
				}
				if got := other.received(); len(got) != 0 {
					t.Fatalf("the other origin received %q", got)
				}
				// Same-origin hops before it still carry the body.
				for i, got := range apiServer.received() {
					if got != "POST "+secret {
						t.Fatalf("API hop %d received %q", i, got)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := other.received(); len(got) != 1 || got[0] != tc.wantSent {
				t.Fatalf("the other origin received %q, want [%q]", got, tc.wantSent)
			}
		})
	}
}

func TestBodyRedirectRefusal(t *testing.T) {
	origin := mustURL(t, "https://api.notte.cc/a")
	withBody := func(raw string) *http.Request {
		req, _ := http.NewRequest(http.MethodPost, raw, strings.NewReader("x"))
		return req
	}
	noBody, _ := http.NewRequest(http.MethodGet, "https://elsewhere.example.com/", nil)
	emptyBody, _ := http.NewRequest(http.MethodPost, "https://elsewhere.example.com/", strings.NewReader(""))
	for _, tc := range []struct {
		name    string
		req     *http.Request
		refused bool
	}{
		{"same origin", withBody("https://api.notte.cc/b"), false},
		{"host case", withBody("https://API.Notte.CC/b"), false},
		{"other host", withBody("https://elsewhere.example.com/b"), true},
		{"subdomain", withBody("https://x.api.notte.cc/b"), true},
		{"other port", withBody("https://api.notte.cc:8443/b"), true},
		{"explicit default port", withBody("https://api.notte.cc:443/b"), true},
		{"other scheme", withBody("http://api.notte.cc/b"), true},
		{"no body", noBody, false},
		{"empty body", emptyBody, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := BodyRedirectRefusal(tc.req, origin)
			if (err != nil) != tc.refused {
				t.Fatalf("refused = %v (%v), want %v", err != nil, err, tc.refused)
			}
		})
	}
}
