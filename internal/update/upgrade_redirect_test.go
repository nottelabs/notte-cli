package update

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// redirectingServer answers every request with a 302 to target.
func redirectingServer(t *testing.T, target func() string) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target(), http.StatusFound)
	}))
	t.Cleanup(server.Close)
	return server
}

// countingScriptServer serves script and counts the requests it answered.
func countingScriptServer(t *testing.T, newServer func(http.Handler) *httptest.Server, script string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(script))
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

func TestFetchInstallScript_RefusesDowngradeRedirect(t *testing.T) {
	plain, hits := countingScriptServer(t, httptest.NewServer, "echo marker\n")
	start := redirectingServer(t, func() string { return plain.URL + "/install.sh" })
	setInstallScriptURL(t, start.URL+"/install-cli.sh")

	_, err := fetchInstallScript(context.Background(), start.Client())
	if err == nil || !strings.Contains(err.Error(), "insecure URL") {
		t.Fatalf("expected an https to http redirect to be refused, got %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("the plain HTTP server was requested %d times", hits.Load())
	}
}

func TestFetchInstallScript_RefusesRedirectToAnotherHost(t *testing.T) {
	other, hits := countingScriptServer(t, httptest.NewTLSServer, "echo marker\n")
	start := redirectingServer(t, func() string { return other.URL + "/install.sh" })
	setInstallScriptURL(t, start.URL+"/install-cli.sh")

	_, err := fetchInstallScript(context.Background(), start.Client())
	if err == nil || !strings.Contains(err.Error(), "unexpected host") {
		t.Fatalf("expected a redirect to another host to be refused, got %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("the other host was requested %d times", hits.Load())
	}
}

func TestFetchInstallScript_FollowsRedirectOnTheSameHost(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/install.sh" {
			http.Redirect(w, r, "/install.sh", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte("echo ok\n"))
	}))
	defer server.Close()
	setInstallScriptURL(t, server.URL+"/install-cli.sh")

	script, err := fetchInstallScript(context.Background(), server.Client())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if script != "echo ok\n" {
		t.Errorf("script = %q", script)
	}
}

func TestInstallLatest_DoesNotRunAScriptReachedThroughADowngrade(t *testing.T) {
	skipOnWindows(t)
	marker := filepath.Join(t.TempDir(), "ran")
	plain, _ := countingScriptServer(t, httptest.NewServer, "touch '"+marker+"'\n")
	start := redirectingServer(t, func() string { return plain.URL + "/install.sh" })
	setInstallScriptURL(t, start.URL+"/install-cli.sh")

	var buf bytes.Buffer
	if err := installLatest(start.Client(), &buf, "/target"); err == nil {
		t.Fatal("expected the upgrade to fail")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the script served over plain HTTP ran")
	}
}

func redirectHop(t *testing.T, rawURL string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestCheckInstallScriptRedirect(t *testing.T) {
	setInstallScriptURL(t, InstallScriptURL)
	chain := func(urls ...string) error {
		var via []*http.Request
		for _, u := range urls[:len(urls)-1] {
			via = append(via, redirectHop(t, u))
		}
		return checkInstallScriptRedirect(redirectHop(t, urls[len(urls)-1]), via)
	}
	const raw = "https://raw.githubusercontent.com/nottelabs/notte-cli/main/install.sh"

	// The chain notte.cc answers with today.
	if err := chain(InstallScriptURL, "https://www.notte.cc/install-cli.sh"); err != nil {
		t.Errorf("notte.cc to www.notte.cc: %v", err)
	}
	if err := chain(InstallScriptURL, "https://www.notte.cc/install-cli.sh", raw); err != nil {
		t.Errorf("www.notte.cc to GitHub: %v", err)
	}

	refused := map[string][]string{
		"downgrade to http":              {InstallScriptURL, "http://raw.githubusercontent.com/nottelabs/notte-cli/main/install.sh"},
		"downgrade later in the chain":   {InstallScriptURL, "https://www.notte.cc/install-cli.sh", "http://www.notte.cc/install-cli.sh"},
		"another host":                   {InstallScriptURL, "https://attacker.example/install.sh"},
		"another host after an allowed":  {InstallScriptURL, "https://www.notte.cc/install-cli.sh", raw, "https://attacker.example/install.sh"},
		"allowed name as a subdomain":    {InstallScriptURL, "https://raw.githubusercontent.com.attacker.example/install.sh"},
		"allowed name with another port": {InstallScriptURL, "https://raw.githubusercontent.com:8443/install.sh"},
		"URL credentials":                {InstallScriptURL, "https://user:pass@raw.githubusercontent.com/nottelabs/notte-cli/main/install.sh"},
		"another repository on GitHub":   {InstallScriptURL, "https://www.notte.cc/install-cli.sh", "https://raw.githubusercontent.com/attacker/notte-cli/main/install.sh"},
		"a repository named like ours":   {InstallScriptURL, "https://raw.githubusercontent.com/nottelabs/notte-cli-fork/main/install.sh"},
		"dot segments out of the prefix": {InstallScriptURL, "https://raw.githubusercontent.com/nottelabs/notte-cli/../../attacker/repo/main/install.sh"},
		"escaped dot segments":           {InstallScriptURL, "https://raw.githubusercontent.com/nottelabs/notte-cli/%2e%2e/%2e%2e/attacker/repo/main/install.sh"},
		"escaped separator":              {InstallScriptURL, "https://raw.githubusercontent.com/nottelabs/notte-cli%2F..%2F..%2Fattacker/main/install.sh"},
		"another scheme":                 {InstallScriptURL, "ftp://raw.githubusercontent.com/install.sh"},
	}
	for name, urls := range refused {
		if err := chain(urls...); err == nil {
			t.Errorf("%s: redirect was allowed", name)
		}
	}

	var via []*http.Request
	for range 10 {
		via = append(via, redirectHop(t, InstallScriptURL))
	}
	if err := checkInstallScriptRedirect(redirectHop(t, raw), via); err == nil {
		t.Error("expected the redirect limit to apply")
	}
}
