package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
			case "Runtime.evaluate":
				if req.Params["expression"] != readWebStorage {
					t.Error("snapshot must only read storage")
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
			case "Runtime.evaluate":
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
