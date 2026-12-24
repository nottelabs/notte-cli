package testutil

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ChromiumForTest finds a Chromium binary for tests that drive a real browser:
// NOTTE_TEST_CHROMIUM, then the usual names on PATH, then Google Chrome on
// macOS. The test is skipped without one.
func ChromiumForTest(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("NOTTE_TEST_CHROMIUM"); path != "" {
		return path
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome-headless-shell"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	if runtime.GOOS == "darwin" {
		path := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	t.Skip("no Chromium found; set NOTTE_TEST_CHROMIUM to run the live browser tests")
	return ""
}

// StartChromium launches a headless Chromium on a private profile, opens the
// given pages and returns its debugger HTTP origin.
func StartChromium(t *testing.T, pages ...string) string {
	t.Helper()
	binary := ChromiumForTest(t)
	// Not t.TempDir: its cleanup fails the test when the browser's helper
	// processes are still writing to the profile as it is removed.
	profile, err := os.MkdirTemp("", "notte-chromium-")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{
		"--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + profile,
		"--use-mock-keychain", "--password-store=basic", "--no-first-run", "--no-default-browser-check",
		"--disable-background-networking", "--disable-extensions", "--disable-gpu",
	}
	if runtime.GOOS == "linux" {
		// CI runners' AppArmor can refuse Chromium's sandbox; these pages are
		// local test fixtures.
		args = append(args, "--no-sandbox")
	}
	cmd := exec.Command(binary, append(args, "about:blank")...)
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start Chromium: %v", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		// Ask the browser to quit first, so it stops its helper processes
		// itself; os.Interrupt is not supported on Windows, where Kill follows.
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
		}
		for range 50 {
			if os.RemoveAll(profile) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Logf("could not remove the test browser profile %s", profile)
	})
	portFile := filepath.Join(profile, "DevToolsActivePort")
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(portFile); err == nil {
			if port, _, ok := strings.Cut(string(data), "\n"); ok && port != "" {
				endpoint := "http://127.0.0.1:" + port
				for _, page := range pages {
					request, err := http.NewRequest(http.MethodPut, endpoint+"/json/new?"+page, nil)
					if err != nil {
						t.Fatal(err)
					}
					response, err := http.DefaultClient.Do(request)
					if err != nil {
						t.Fatal(err)
					}
					_ = response.Body.Close()
				}
				return endpoint
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("Chromium did not open its debugger port")
	return ""
}

// ServeSites serves each page body at http://<name>.localhost:<port>/, which
// Chromium resolves to loopback, so each name is its own origin.
func ServeSites(t *testing.T, pages map[string]string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, _, _ := strings.Cut(r.Host, ".")
		body, ok := pages[name]
		if !ok || r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, body)
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
}

// WaitForPages waits until every page has run its script (its title is "ready").
func WaitForPages(t *testing.T, endpoint string, count int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var targets []struct {
			Type  string `json:"type"`
			Title string `json:"title"`
		}
		if response, err := http.Get(endpoint + "/json/list"); err == nil {
			_ = json.NewDecoder(response.Body).Decode(&targets)
			_ = response.Body.Close()
		}
		ready := 0
		for _, target := range targets {
			if target.Type == "page" && target.Title == "ready" {
				ready++
			}
		}
		if ready >= count {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("pages did not load")
}

// PageWebSocket returns the debugger WebSocket URL of the page open on origin.
func PageWebSocket(t *testing.T, endpoint, origin string) string {
	t.Helper()
	var targets []struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		WebSocket string `json:"webSocketDebuggerUrl"`
	}
	response, err := http.Get(endpoint + "/json/list")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if err := json.NewDecoder(response.Body).Decode(&targets); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if target.Type == "page" && strings.HasPrefix(target.URL, origin+"/") {
			return target.WebSocket
		}
	}
	t.Fatalf("no page open on %s", origin)
	return ""
}
