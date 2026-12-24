package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func cdpFixture(t *testing.T, sessions []string, fail bool, rawSnapshots ...string) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	upgrader := websocket.Upgrader{CheckOrigin: func(_ *http.Request) bool { return true }}
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/list" {
			targets := []map[string]string{}
			for i := range sessions {
				targets = append(targets, map[string]string{"type": "page", "url": fmt.Sprintf("https://bsky.app/feed/%d", i), "webSocketDebuggerUrl": strings.Replace(server.URL, "http:", "ws:", 1) + fmt.Sprintf("/page/%d", i)})
			}
			targets = append(targets, map[string]string{"type": "page", "url": "https://unrelated.test/account", "webSocketDebuggerUrl": "ws://127.0.0.1:1/not-allowed"})
			_ = json.NewEncoder(w).Encode(targets)
			return
		}
		var index int
		if _, err := fmt.Sscanf(r.URL.Path, "/page/%d", &index); err != nil {
			t.Error(err)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			var req struct {
				ID     int            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			if err := conn.WriteJSON(map[string]any{"method": "Network.event", "params": map[string]any{}}); err != nil {
				return
			}
			if fail {
				_ = conn.WriteJSON(map[string]any{"id": req.ID, "error": map[string]any{"code": -1, "message": "synthetic-private-token"}})
				return
			}
			var result any
			switch req.Method {
			case "Network.getAllCookies":
				result = map[string]any{"cookies": []map[string]any{{"name": "login", "value": "synthetic-cookie", "domain": "bsky.app", "path": "/", "session": true}, {"name": "other", "value": "unrelated-private", "domain": "unrelated.test", "path": "/"}, {"name": "partitioned", "value": "excluded", "domain": "bsky.app", "path": "/", "partitionKey": map[string]any{"topLevelSite": "https://other.test"}}}}
			case "Page.getFrameTree":
				result = map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "main", "securityOrigin": "https://bsky.app"}}}
			case "Runtime.enable":
				result = map[string]any{}
			case "Page.createIsolatedWorld":
				if req.Params["frameId"] != "main" {
					t.Error("isolated world must be created in the main frame")
				}
				if err := conn.WriteJSON(map[string]any{"method": "Runtime.executionContextCreated", "params": map[string]any{"context": map[string]any{"id": 7, "uniqueId": "world-7", "name": "notte-profile-sync", "auxData": map[string]any{"frameId": "main"}}}}); err != nil {
					return
				}
				result = map[string]any{"executionContextId": 7}
			case "Runtime.evaluate":
				if req.Params["expression"] != readWebStorage {
					t.Error("snapshot must only read storage")
				}
				if req.Params["uniqueContextId"] != "world-7" {
					t.Error("page scripts must run in the isolated world")
				}
				snapshot, _ := json.Marshal(map[string]any{"origin": "https://bsky.app", "local": map[string]string{"BSKY_STORAGE": "synthetic-local-login"}, "session": map[string]string{"tab": sessions[index]}})
				if len(rawSnapshots) > 0 {
					snapshot = []byte(rawSnapshots[0])
				}
				result = map[string]any{"result": map[string]any{"type": "string", "value": string(snapshot)}}
			default:
				t.Error("unexpected mutating CDP command", req.Method)
				return
			}
			if err := conn.WriteJSON(map[string]any{"id": req.ID, "result": result}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestLiveStateFiltersAndDeduplicatesWithoutMutatingPages(t *testing.T) {
	s := cdpFixture(t, []string{"same-tab-state", "same-tab-state"}, false)
	state, err := ReadCDPState(context.Background(), s.URL, []string{"bsky.app"})
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Cookies) != 1 || state.Cookies[0].Name != "login" || state.SessionStorage["https://bsky.app"]["tab"] != "same-tab-state" {
		t.Fatal("incorrect cookie or storage scope")
	}
}

func TestLiveStateRefusesConflictingTabSessions(t *testing.T) {
	s := cdpFixture(t, []string{"account-one", "account-two"}, false)
	state, err := ReadCDPState(context.Background(), s.URL, []string{"bsky.app"})
	if err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatal("ambiguous account state must not be silently selected")
	}
	if len(state.LocalStorage) != 0 {
		t.Fatal("partial snapshot escaped after failure")
	}
}

func TestLiveStateFailureDoesNotExposeBrowserValues(t *testing.T) {
	s := cdpFixture(t, []string{"state"}, true)
	_, err := ReadCDPState(context.Background(), s.URL, []string{"bsky.app"})
	if err == nil || strings.Contains(err.Error(), "synthetic-private-token") {
		t.Fatal("browser error leaked private data")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	_, err = ReadCDPState(ctx, "http://127.0.0.1:1", nil)
	if err == nil {
		t.Fatal("unreachable browser accepted")
	}
}

func TestLiveStateRefusesInvalidEndpoints(t *testing.T) {
	for _, endpoint := range []string{"file:///etc/passwd", "http://user:password@localhost:9222", "http://localhost:9222/?secret=x"} {
		if _, err := ReadCDPState(context.Background(), endpoint, nil); err == nil {
			t.Fatal("invalid endpoint accepted")
		}
	}
}

func TestLiveStateCancellationInterruptsBlockedRead(t *testing.T) {
	connected := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := websocket.Upgrader{}
		conn, err := u.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		close(connected)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := ReadCDPState(ctx, strings.Replace(server.URL, "http:", "ws:", 1), nil); done <- err }()
	<-connected
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled read succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not interrupt browser snapshot")
	}
}

func TestConcurrentLiveSnapshotsRemainIndependent(t *testing.T) {
	s := cdpFixture(t, []string{"same"}, false)
	var wait sync.WaitGroup
	for range 25 {
		wait.Go(func() {
			state, err := ReadCDPState(context.Background(), s.URL, []string{"bsky.app"})
			if err != nil || state.LocalStorage["https://bsky.app"]["BSKY_STORAGE"] != "synthetic-local-login" {
				t.Error("concurrent snapshot failed", err)
			}
		})
	}
	wait.Wait()
}

func TestLiveStorageUnicodeValidation(t *testing.T) {
	for _, raw := range []string{
		`{"local":{"\ud800":"value"}}`,
		`{"session":{"key":"\udfff"}}`,
		`{"local":{"key":"\ud800x"}}`,
		`{"local":{"key":"\ud800\u0041"}}`,
		"{\"key\":\"\xff\"}",
	} {
		if validJSONUnicode(raw) {
			t.Error("unsupported live storage string was accepted")
		}
	}
	for _, raw := range []string{
		`{"key":"\ud83d\udd10"}`,
		`{"key":"\\ud800"}`,
		`{"key":"日本語🔐\u0000\""}`,
	} {
		if !validJSONUnicode(raw) {
			t.Error("valid browser string was rejected")
		}
	}
}

func TestLiveStateRefusesUnsupportedUnicodeBeforeUpload(t *testing.T) {
	for _, snapshot := range []string{
		`{"origin":"https://bsky.app","local":{"\ud800":"value"},"session":{}}`,
		`{"origin":"https://bsky.app","local":{},"session":{"key":"\udfff"}}`,
	} {
		s := cdpFixture(t, []string{"state"}, false, snapshot)
		state, err := ReadCDPState(context.Background(), s.URL, []string{"bsky.app"})
		if err == nil || !strings.Contains(err.Error(), "Unicode") || len(state.Cookies) > 0 || len(state.LocalStorage) > 0 {
			t.Fatal("unsupported live strings must abort the entire snapshot", err)
		}
	}
}

// xChatFixture serves two x.com tabs. Each answers the web storage read and
// the OPFS read; opfs is the page's OPFS answer and reads counts OPFS reads.
func xChatFixture(t *testing.T, opfs map[string]any, reads *int) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	var mu sync.Mutex
	upgrader := websocket.Upgrader{CheckOrigin: func(_ *http.Request) bool { return true }}
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/list" {
			ws := strings.Replace(server.URL, "http:", "ws:", 1)
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"type": "page", "url": "https://x.com/i/chat", "webSocketDebuggerUrl": ws + "/page/0"},
				{"type": "page", "url": "https://x.com/home", "webSocketDebuggerUrl": ws + "/page/1"},
			})
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			var req struct {
				ID     int            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			var result any
			switch req.Method {
			case "Network.getAllCookies":
				result = map[string]any{"cookies": []map[string]any{{"name": "auth_token", "value": "synthetic", "domain": ".x.com", "path": "/", "session": true}}}
			case "Page.getFrameTree":
				result = map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "main", "securityOrigin": "https://x.com"}}}
			case "Runtime.enable":
				result = map[string]any{}
			case "Page.createIsolatedWorld":
				if err := conn.WriteJSON(map[string]any{"method": "Runtime.executionContextCreated", "params": map[string]any{"context": map[string]any{"id": 7, "uniqueId": "world-7", "name": "notte-profile-sync", "auxData": map[string]any{"frameId": "main"}}}}); err != nil {
					return
				}
				result = map[string]any{"executionContextId": 7}
			case "Runtime.evaluate":
				if req.Params["uniqueContextId"] != "world-7" {
					t.Error("page scripts must run in the isolated world")
				}
				expression, _ := req.Params["expression"].(string)
				var value []byte
				switch {
				case expression == readWebStorage:
					value, _ = json.Marshal(map[string]any{"origin": "https://x.com", "local": map[string]string{}, "session": map[string]string{}})
				case strings.HasPrefix(expression, readOPFSScript) && req.Params["awaitPromise"] == true:
					mu.Lock()
					*reads++
					mu.Unlock()
					value, _ = json.Marshal(opfs)
				default:
					t.Error("unexpected evaluation")
					return
				}
				result = map[string]any{"result": map[string]any{"type": "string", "value": string(value)}}
			default:
				t.Error("unexpected mutating CDP command", req.Method)
				return
			}
			if err := conn.WriteJSON(map[string]any{"id": req.ID, "result": result}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestLiveStateReadsXChatKeyFileOnceAcrossTabs(t *testing.T) {
	key := append([]byte("SQLite format 3\x00"), make([]byte, 50_000)...)
	file, err := encodeOPFSFile("backups/chat_1466.db", key)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	s := xChatFixture(t, map[string]any{"origin": "https://x.com", "files": []OPFSFile{file}, "skipped": 0}, &reads)
	state, err := ReadCDPState(context.Background(), s.URL, []string{"x.com"})
	if err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Fatalf("OPFS read %d times, want once for the origin's two tabs", reads)
	}
	files := state.OPFS["https://x.com"]
	if len(files) != 1 || files[0].Path != "backups/chat_1466.db" || files[0].Size != int64(len(key)) || !bytes.Equal(gunzip(t, files[0].GzipBase64), key) {
		t.Fatalf("key file does not round-trip: %d files", len(files))
	}
}

func TestLiveStateLeavesOutXChatWhenAFileIsOversized(t *testing.T) {
	file, err := encodeOPFSFile("backups/chat_1.db", []byte("key"))
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	s := xChatFixture(t, map[string]any{"origin": "https://x.com", "files": []OPFSFile{file}, "skipped": 1}, &reads)
	state, err := ReadCDPState(context.Background(), s.URL, []string{"x.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, sent := state.OPFS["https://x.com"]; sent || state.OPFSSkipped != 1 || reads != 1 {
		t.Fatalf("oversized file: origin sent %v, skipped %d, reads %d; want the origin left out, counted once", sent, state.OPFSSkipped, reads)
	}
}

func TestLiveStateRefusesAnOPFSFileProfilesDoNotKeep(t *testing.T) {
	file, err := encodeOPFSFile("backups/other.db", []byte("cache"))
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	s := xChatFixture(t, map[string]any{"origin": "https://x.com", "files": []OPFSFile{file}, "skipped": 0}, &reads)
	if _, err := ReadCDPState(context.Background(), s.URL, []string{"x.com"}); err == nil {
		t.Fatal("a file outside the allowlist was accepted")
	}
}

// pageFixture serves one page target listed at targetURL whose main frame the
// browser reports on frameOrigin and whose storage read answers snapshot. The
// isolated world is announced in announceFrame (default "main"); "-" announces
// none.
func pageFixture(t *testing.T, targetURL, frameOrigin, snapshot string, announceFrame ...string) *httptest.Server {
	t.Helper()
	announce := "main"
	if len(announceFrame) > 0 {
		announce = announceFrame[0]
	}
	var server *httptest.Server
	upgrader := websocket.Upgrader{}
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/list" {
			_ = json.NewEncoder(w).Encode([]map[string]string{{"type": "page", "url": targetURL, "webSocketDebuggerUrl": strings.Replace(server.URL, "http:", "ws:", 1) + "/page"}})
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			var req struct {
				ID     int            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			var result any
			switch req.Method {
			case "Network.getAllCookies":
				result = map[string]any{"cookies": []any{}}
			case "Page.getFrameTree":
				result = map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "main", "securityOrigin": frameOrigin}}}
			case "Runtime.enable":
				result = map[string]any{}
			case "Page.createIsolatedWorld":
				if announce != "-" {
					if err := conn.WriteJSON(map[string]any{"method": "Runtime.executionContextCreated", "params": map[string]any{"context": map[string]any{"id": 7, "uniqueId": "world-7", "name": "notte-profile-sync", "auxData": map[string]any{"frameId": announce}}}}); err != nil {
						return
					}
				}
				result = map[string]any{"executionContextId": 7}
			case "Runtime.evaluate":
				if req.Params["uniqueContextId"] != "world-7" || req.Params["contextId"] != nil {
					t.Error("page scripts must run in the announced isolated world, selected by its unique id")
				}
				result = map[string]any{"result": map[string]any{"type": "string", "value": snapshot}}
			default:
				t.Error("unexpected CDP command", req.Method)
				return
			}
			if err := conn.WriteJSON(map[string]any{"id": req.ID, "result": result}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// Storage is filed under the origin of the tab it came from: an answer naming
// another origin, even one --domain allows, is refused rather than saved for it.
func TestLiveStateRefusesStorageForAnotherOrigin(t *testing.T) {
	for _, tc := range []struct{ name, targetURL, frameOrigin, reported string }{
		{"answer names a sibling", "https://evil.bsky.app/", "https://evil.bsky.app", "https://bsky.app"},
		{"answer names a parent", "https://bsky.app/feed", "https://bsky.app", "https://admin.bsky.app"},
		{"answer changes the scheme", "https://bsky.app/", "https://bsky.app", "http://bsky.app"},
		{"answer changes the port", "https://bsky.app/", "https://bsky.app", "https://bsky.app:8443"},
		{"frame differs from the listed tab", "https://evil.bsky.app/", "https://bsky.app", "https://bsky.app"},
		{"frame outside --domain", "https://bsky.app/", "https://other.test", "https://bsky.app"},
		{"opaque frame origin", "https://bsky.app/", "null", "https://bsky.app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, _ := json.Marshal(map[string]any{"origin": tc.reported, "local": map[string]string{"login": "ATTACKER"}, "session": map[string]string{}})
			s := pageFixture(t, tc.targetURL, tc.frameOrigin, string(snapshot))
			state, err := ReadCDPState(context.Background(), s.URL, []string{"bsky.app"})
			if err == nil || len(state.LocalStorage) > 0 {
				t.Fatalf("storage filed under an origin the tab is not on: %v", state.LocalStorage)
			}
		})
	}
	// A page WebSocket URL names no page: the frame origin alone selects it.
	s := pageFixture(t, "", "https://other.test", "{}")
	page := strings.Replace(s.URL, "http:", "ws:", 1) + "/page"
	if _, err := ReadCDPState(context.Background(), page, []string{"bsky.app"}); err == nil || !strings.Contains(err.Error(), "not an HTTP(S) site --domain selects") {
		t.Fatalf("a page outside --domain was read through its WebSocket URL: %v", err)
	}
	// Case in the listed URL does not change the origin.
	snapshot, _ := json.Marshal(map[string]any{"origin": "https://bsky.app", "local": map[string]string{"login": "own"}, "session": map[string]string{}})
	s = pageFixture(t, "https://BSKY.app/feed", "https://bsky.app", string(snapshot))
	state, err := ReadCDPState(context.Background(), s.URL, []string{"bsky.app"})
	if err != nil || state.LocalStorage["https://bsky.app"]["login"] != "own" {
		t.Fatalf("the tab's own storage was refused: %v", err)
	}
}

// Reads run only in a world the browser announced in the page's main frame,
// selected by its unique id: an execution context id alone can name another
// renderer's context after a process swap.
func TestLiveStateRefusesAWorldTheBrowserDidNotAnnounce(t *testing.T) {
	snapshot, _ := json.Marshal(map[string]any{"origin": "https://bsky.app", "local": map[string]string{"login": "ATTACKER"}, "session": map[string]string{}})
	for _, announce := range []string{"-", "other-frame"} {
		s := pageFixture(t, "https://bsky.app/", "https://bsky.app", string(snapshot), announce)
		state, err := ReadCDPState(context.Background(), s.URL, []string{"bsky.app"})
		if err == nil || !strings.Contains(err.Error(), "isolated world") || len(state.LocalStorage) > 0 {
			t.Fatalf("announced in %q: storage read in a world the browser did not confirm: %v", announce, err)
		}
	}
}

// Every script the live sync runs in a page goes through evaluateInPageWorld,
// which runs it in an isolated world: in the page's own world the page can
// replace the built-ins the script reads with. This fails when any other code
// in the module names a CDP method that runs script.
func TestPageScriptsRunOnlyInTheIsolatedWorld(t *testing.T) {
	scriptMethods := map[string]bool{`"Runtime.evaluate"`: true, `"Runtime.callFunctionOn"`: true, `"Runtime.compileScript"`: true, `"Runtime.runScript"`: true, `"Page.addScriptToEvaluateOnNewDocument"`: true}
	root := filepath.Join("..", "..")
	found := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "testdata" || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			ast.Inspect(decl, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING || !scriptMethods[literal.Value] {
					return true
				}
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Name.Name != "evaluateInPageWorld" || !strings.HasSuffix(filepath.ToSlash(path), "internal/browser/cdp_state.go") {
					t.Errorf("%s runs page script with %s outside evaluateInPageWorld", path, literal.Value)
				}
				found++
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found != 1 {
		t.Fatalf("found %d script-running CDP calls, want exactly the one in evaluateInPageWorld", found)
	}
}
