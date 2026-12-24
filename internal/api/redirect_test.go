package api

import (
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
	resp, err := client.HTTPClient().Post(apiServer.URL+"/here", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_, err = client.HTTPClient().Post(apiServer.URL+"/away", "application/json", strings.NewReader("{}"))
	if err == nil || !strings.Contains(err.Error(), "insecure URL") {
		t.Fatalf("redirect to a remote plain-HTTP host was not refused: %v", err)
	}
	if reached.Load() != 2 {
		t.Fatalf("target reached %d times, want 2", reached.Load())
	}
}
