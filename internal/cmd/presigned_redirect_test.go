package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// target is a server a refused download must never reach.
func target(t *testing.T, tls bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("internal-marker"))
	})
	var server *httptest.Server
	if tls {
		server = httptest.NewTLSServer(handler)
	} else {
		server = httptest.NewServer(handler)
	}
	t.Cleanup(server.Close)
	return server, &hits
}

// redirector answers every request with a redirect to location.
func redirector(t *testing.T, tls bool, status int, location func() string) *httptest.Server {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, location(), status)
	})
	var server *httptest.Server
	if tls {
		server = httptest.NewTLSServer(handler)
	} else {
		server = httptest.NewServer(handler)
	}
	t.Cleanup(server.Close)
	return server
}

func refusedGet(t *testing.T, client *http.Client, rawURL string) error {
	t.Helper()
	resp, err := getPresigned(context.Background(), client, rawURL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("GET %s: expected a refusal, got HTTP %d", rawURL, resp.StatusCode)
	}
	return err
}

// A presigned URL is fetched from the URL the API named, never from where a
// redirect points: storage does not redirect, so a redirect means the URL or the
// answer is not what the API meant to hand out.
func TestGetPresignedRefusesEveryRedirect(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			httpTarget, httpHits := target(t, false)
			httpsTarget, httpsHits := target(t, true)

			cases := []struct {
				name     string
				tls      bool
				location string
			}{
				{"https to plain http on loopback", true, httpTarget.URL + "/internal"},
				{"https to another https host", true, strings.Replace(httpsTarget.URL, "127.0.0.1", "[::1]", 1) + "/internal"},
				{"https to the same host", true, ""},
				{"loopback http to loopback http", false, httpTarget.URL + "/internal"},
			}
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					var self string
					server := redirector(t, c.tls, status, func() string {
						if c.location == "" {
							return self + "/other?X-Amz-Signature=NEXT-SIG"
						}
						return c.location + "?X-Amz-Signature=NEXT-SIG"
					})
					self = server.URL
					err := refusedGet(t, server.Client(), server.URL+"/code.py?"+signature)
					if !strings.Contains(err.Error(), "redirect") {
						t.Errorf("error should say a redirect was refused: %v", err)
					}
					if strings.Contains(err.Error(), "SIG") {
						t.Errorf("error leaks a signature: %v", err)
					}
				})
			}
			if httpHits.Load() != 0 || httpsHits.Load() != 0 {
				t.Fatalf("a redirect target was requested (http %d, https %d)", httpHits.Load(), httpsHits.Load())
			}
		})
	}
}

// A chain of redirects is refused at its first hop, so the second hop's
// target never gets a request.
func TestGetPresignedRefusesAChainedRedirect(t *testing.T) {
	final, hits := target(t, false)
	second := redirector(t, true, http.StatusFound, func() string { return final.URL + "/internal" })
	first := redirector(t, true, http.StatusFound, func() string { return second.URL + "/hop" })

	_ = refusedGet(t, first.Client(), first.URL+"/replay.mp4")
	if hits.Load() != 0 {
		t.Fatal("the end of the redirect chain was requested")
	}
}

// The client a caller passes keeps its own redirect policy for its other uses:
// getPresigned applies its rule to a copy.
func TestGetPresignedDoesNotChangeTheCallersClient(t *testing.T) {
	final, _ := target(t, true)
	server := redirector(t, true, http.StatusFound, func() string { return final.URL })
	client := server.Client()

	_ = refusedGet(t, client, server.URL)
	if client.CheckRedirect != nil {
		t.Fatal("getPresigned changed the caller's client")
	}
}

// Before any request: HTTPS, or plain HTTP only to a loopback name, and never
// URL credentials. Forms that only look like loopback are refused.
func TestGetPresignedRefusesAnInsecureURLBeforeSendingIt(t *testing.T) {
	var sent atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		sent.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	for _, rawURL := range []string{
		"http://files.example.test/code.py?" + signature,
		"http://10.0.0.1/internal",
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.2:8080/internal",
		"http://0.0.0.0:8080/internal",
		"http://[::ffff:127.0.0.1]:8080/internal",
		"http://localhost.example.test/internal",
		"http://127.0.0.1.nip.io/internal",
		"ftp://files.example.test/code.py",
		"file:///etc/passwd",
		"https://user:pass@files.example.test/code.py",
		"http://user@127.0.0.1:8080/code.py",
		"//files.example.test/code.py",
		"/code.py",
	} {
		err := refusedGet(t, client, rawURL)
		if strings.Contains(err.Error(), "SECRET-SIG") || strings.Contains(err.Error(), "pass") {
			t.Errorf("%s: error leaks the URL's secrets: %v", rawURL, err)
		}
	}
	if sent.Load() != 0 {
		t.Fatalf("%d refused URLs were sent", sent.Load())
	}
}

func TestGetPresignedAllowsHTTPSAndLoopbackHTTP(t *testing.T) {
	httpsServer, _ := target(t, true)
	httpServer, _ := target(t, false)
	for _, c := range []struct {
		client *http.Client
		url    string
	}{
		{httpsServer.Client(), httpsServer.URL + "/code.py?" + signature},
		{httpServer.Client(), httpServer.URL + "/code.py"},
		{httpServer.Client(), strings.Replace(httpServer.URL, "127.0.0.1", "localhost", 1) + "/code.py"},
	} {
		resp, err := getPresigned(context.Background(), c.client, c.url)
		if err != nil {
			t.Fatalf("GET %s: %v", c.url, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: HTTP %d", c.url, resp.StatusCode)
		}
	}
}

// The real download paths, with the clients they ship with: nothing is saved
// from a redirect target, and it never gets a request.
func TestDownloadsRefuseARedirectedPresignedURL(t *testing.T) {
	final, hits := target(t, false)
	server := redirector(t, false, http.StatusFound, func() string { return final.URL + "/internal" })
	dir := t.TempDir()

	if err := downloadFileWithContext(context.Background(), server.URL+"/code.py", filepath.Join(dir, "code.py")); err == nil {
		t.Error("function and file download followed the redirect")
	}
	if err := downloadNetworkBatch(server.URL+"/batch.json", dir, "batch.json", false); err == nil {
		t.Error("network log download followed the redirect")
	}
	if hits.Load() != 0 {
		t.Fatal("the redirect target was requested")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("files were saved: %v", entries)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
