package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

type cdpConnection struct {
	conn *websocket.Conn
	id   int
	// worlds holds the isolated worlds named pageWorldName that the browser
	// announced (Runtime.executionContextCreated), by execution context id.
	worlds map[int]announcedWorld
}

// announcedWorld is an isolated world as the browser announced it: its frame
// and the id that is unique across the browser, unlike the execution context
// id, which another renderer process can give to one of its own contexts.
type announcedWorld struct {
	uniqueID string
	frameID  string
}

func (c *cdpConnection) call(method string, params any, result any) error {
	c.id++
	if err := c.conn.WriteJSON(map[string]any{"id": c.id, "method": method, "params": params}); err != nil {
		return fmt.Errorf("could not send browser snapshot request")
	}
	for {
		var message struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code int `json:"code"`
			} `json:"error"`
		}
		if err := c.conn.ReadJSON(&message); err != nil {
			return fmt.Errorf("browser disconnected or snapshot timed out; nothing was uploaded")
		}
		if message.Method != "" {
			c.event(message.Method, message.Params)
		}
		if message.ID != c.id {
			continue
		}
		if message.Error != nil {
			return fmt.Errorf("browser refused snapshot operation %s", method)
		}
		if err := json.Unmarshal(message.Result, result); err != nil {
			return fmt.Errorf("invalid browser snapshot response")
		}
		return nil
	}
}

// event records the isolated worlds the sync created from the browser's
// announcements, and ignores every other event.
func (c *cdpConnection) event(method string, params json.RawMessage) {
	if method != "Runtime.executionContextCreated" {
		return
	}
	var created struct {
		Context struct {
			ID       int    `json:"id"`
			UniqueID string `json:"uniqueId"`
			Name     string `json:"name"`
			AuxData  struct {
				FrameID string `json:"frameId"`
			} `json:"auxData"`
		} `json:"context"`
	}
	if json.Unmarshal(params, &created) != nil || created.Context.Name != pageWorldName || created.Context.UniqueID == "" {
		return
	}
	if c.worlds == nil {
		c.worlds = map[int]announcedWorld{}
	}
	c.worlds[created.Context.ID] = announcedWorld{uniqueID: created.Context.UniqueID, frameID: created.Context.AuxData.FrameID}
}

// readWebStorage runs in the page world of evaluateInPageWorld, never in the
// page's own world, where the page can replace JSON, Object and every other
// built-in this reads with.
const readWebStorage = `(() => JSON.stringify({origin:location.origin,local:Object.fromEntries(Object.entries(localStorage)),session:Object.fromEntries(Object.entries(sessionStorage))}))()`

// pageWorldName names the isolated world the sync reads pages in.
const pageWorldName = "notte-profile-sync"

// pageWorld is a page as the browser sees it: the origin of its main frame,
// which the browser computes and the page cannot report for itself, and an
// isolated JavaScript world in that frame. The world shares the page's DOM and
// storage but not its JavaScript objects, so the page's changes to built-ins,
// prototypes and globals do not apply to code that runs there.
type pageWorld struct {
	origin string
	// uniqueContextID names the world across the browser. Reads select it by
	// this id, not by its execution context id: after a process swap the new
	// renderer can reuse that number for the page's own world, while a unique
	// id that no longer exists fails the read.
	uniqueContextID string
}

// openPageWorld finds the page's main frame origin, within domains, and
// creates the isolated world every read of the page runs in. targetURL is the
// page's URL in the debugger's target list, when it gave one; the main frame
// must be on the same origin.
func openPageWorld(c *cdpConnection, targetURL string, domains []string) (pageWorld, error) {
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID             string `json:"id"`
				SecurityOrigin string `json:"securityOrigin"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := c.call("Page.getFrameTree", map[string]any{}, &tree); err != nil {
		return pageWorld{}, err
	}
	frame := tree.FrameTree.Frame
	origin, allowed := storageOrigin(frame.SecurityOrigin, domains)
	if !allowed || frame.ID == "" {
		if targetURL == "" {
			// A page WebSocket URL names no page, so nothing selected it before.
			return pageWorld{}, fmt.Errorf("the page at --cdp-url is not an HTTP(S) site --domain selects")
		}
		return pageWorld{}, fmt.Errorf("selected page changed origin during sync; retry")
	}
	if targetURL != "" {
		if listed, ok := pageOrigin(targetURL, domains); !ok || listed != origin {
			return pageWorld{}, fmt.Errorf("selected page changed origin during sync; retry")
		}
	}
	// Runtime.enable makes the browser announce each new world with its
	// unique id; Page.createIsolatedWorld answers only the context id.
	if err := c.call("Runtime.enable", map[string]any{}, &struct{}{}); err != nil {
		return pageWorld{}, err
	}
	var world struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	if err := c.call("Page.createIsolatedWorld", map[string]any{"frameId": frame.ID, "worldName": pageWorldName}, &world); err != nil {
		return pageWorld{}, err
	}
	announced, ok := c.worlds[world.ExecutionContextID]
	if world.ExecutionContextID == 0 || !ok || announced.frameID != frame.ID {
		// The browser announces the world before it answers; a world it did
		// not announce in this frame is not the one the reads must run in.
		return pageWorld{}, fmt.Errorf("browser did not confirm the isolated world for a selected page; retry")
	}
	return pageWorld{origin: origin, uniqueContextID: announced.uniqueID}, nil
}

// evaluateInPageWorld runs expression in the page's isolated world and returns
// the string it evaluates to. Every script the sync runs in a page goes
// through here: TestPageScriptsRunOnlyInTheIsolatedWorld fails on any other
// Runtime.evaluate. The page can still choose what its own storage holds, so
// callers file the result under world.origin and refuse an answer for any
// other origin.
func evaluateInPageWorld(c *cdpConnection, world pageWorld, expression string, awaitPromise bool) (string, bool, error) {
	var evaluated struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	params := map[string]any{"expression": expression, "uniqueContextId": world.uniqueContextID, "returnByValue": true}
	if awaitPromise {
		params["awaitPromise"] = true
	}
	if err := c.call("Runtime.evaluate", params, &evaluated); err != nil {
		return "", false, err
	}
	return evaluated.Result.Value, len(evaluated.Exception) == 0, nil
}

// pageOrigin is the origin of a page URL, within domains.
func pageOrigin(raw string, domains []string) (string, bool) {
	pageURL, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	pageURL.Path = ""
	pageURL.RawPath = ""
	pageURL.RawQuery = ""
	pageURL.ForceQuery = false
	pageURL.Fragment = ""
	pageURL.RawFragment = ""
	return storageOrigin(pageURL.String(), domains)
}

// ReadCDPState reads live first-party contexts without navigating or modifying
// pages. Distinct tab sessions for one origin cannot fit the cloud profile
// schema: conflicting values fail rather than silently selecting an account.
func ReadCDPState(ctx context.Context, endpoint string, domains []string) (State, error) {
	state := State{LocalStorage: map[string]map[string]string{}, SessionStorage: map[string]map[string]string{}, OPFS: map[string][]OPFSFile{}}
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil {
		return State{}, fmt.Errorf("invalid --cdp-url")
	}
	var targets []struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		WebSocket string `json:"webSocketDebuggerUrl"`
	}
	if u.Scheme == "ws" || u.Scheme == "wss" {
		targets = append(targets, struct {
			Type      string `json:"type"`
			URL       string `json:"url"`
			WebSocket string `json:"webSocketDebuggerUrl"`
		}{Type: "page", WebSocket: endpoint})
	} else {
		if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
			return State{}, fmt.Errorf("use a CDP HTTP origin or page WebSocket URL")
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/json/list", nil)
		if err != nil {
			return State{}, err
		}
		client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
		response, err := client.Do(request)
		if err != nil {
			return State{}, fmt.Errorf("cannot connect to browser debugger; enable remote debugging in a dedicated browser profile")
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusOK {
			return State{}, fmt.Errorf("browser debugger did not return a target list")
		}
		if err := json.NewDecoder(http.MaxBytesReader(nil, response.Body, MaxStateBytes)).Decode(&targets); err != nil {
			return State{}, fmt.Errorf("invalid browser target list")
		}
	}
	seenCookies := map[string]Cookie{}
	pages := 0
	for _, target := range targets {
		if target.Type != "page" || target.WebSocket == "" {
			continue
		}
		if target.URL != "" {
			if _, ok := pageOrigin(target.URL, domains); !ok {
				continue
			}
		}
		pages++
		if err := readTarget(ctx, target.WebSocket, target.URL, domains, &state, seenCookies); err != nil {
			return State{}, err
		}
	}
	if pages == 0 {
		return State{}, fmt.Errorf("no open HTTP(S) page matches --domain; open the signed-in site and retry")
	}
	for _, cookie := range seenCookies {
		state.Cookies = append(state.Cookies, cookie)
	}
	return state, checkStateSize(state)
}

func readTarget(ctx context.Context, endpoint, targetURL string, domains []string, state *State, cookies map[string]Cookie) error {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, endpoint, nil)
	if err != nil {
		return fmt.Errorf("cannot connect to browser page debugger")
	}
	defer func() { _ = conn.Close() }()
	stopCancellation := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancellation()
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetReadDeadline(deadline); err != nil {
		return err
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	conn.SetReadLimit(MaxStateBytes)
	c := cdpConnection{conn: conn}
	var cookieResult struct {
		Cookies []struct {
			Name         string          `json:"name"`
			Value        string          `json:"value"`
			Domain       string          `json:"domain"`
			Path         string          `json:"path"`
			Secure       bool            `json:"secure"`
			HTTPOnly     bool            `json:"httpOnly"`
			SameSite     string          `json:"sameSite"`
			Expires      float64         `json:"expires"`
			Session      bool            `json:"session"`
			PartitionKey json.RawMessage `json:"partitionKey"`
		} `json:"cookies"`
	}
	if err := c.call("Network.getAllCookies", map[string]any{}, &cookieResult); err != nil {
		return err
	}
	for _, raw := range cookieResult.Cookies {
		if len(raw.PartitionKey) > 0 && string(raw.PartitionKey) != "null" {
			continue
		}
		if !domainMatches(raw.Domain, normalizeDomains(domains)) {
			continue
		}
		if !raw.Session && raw.Expires > 0 && raw.Expires <= float64(time.Now().Unix()) {
			continue
		}
		cookie := Cookie{Name: raw.Name, Value: raw.Value, Domain: raw.Domain, Path: raw.Path, Secure: raw.Secure, HTTPOnly: raw.HTTPOnly, SameSite: raw.SameSite, Expires: raw.Expires, Session: raw.Session}
		key := raw.Domain + "\x00" + raw.Path + "\x00" + raw.Name
		if prior, ok := cookies[key]; ok && prior != cookie {
			return fmt.Errorf("open browser contexts have conflicting cookies; select a single account and retry")
		}
		cookies[key] = cookie
	}
	world, err := openPageWorld(&c, targetURL, domains)
	if err != nil {
		return err
	}
	value, ok, err := evaluateInPageWorld(&c, world, readWebStorage, false)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("browser storage is unavailable on a selected page")
	}
	var snapshot struct {
		Origin  string            `json:"origin"`
		Local   map[string]string `json:"local"`
		Session map[string]string `json:"session"`
	}
	if !validJSONUnicode(value) {
		return fmt.Errorf("live storage contains unsupported Unicode; nothing was uploaded")
	}
	if err := json.Unmarshal([]byte(value), &snapshot); err != nil {
		return fmt.Errorf("invalid browser storage snapshot")
	}
	// The world reads the frame the browser named: an answer for another
	// origin means the page navigated in between.
	origin := world.origin
	if reported, ok := storageOrigin(snapshot.Origin, domains); !ok || reported != origin {
		return fmt.Errorf("selected page changed origin during sync; retry")
	}
	for _, item := range []struct {
		target map[string]map[string]string
		source map[string]string
	}{{state.LocalStorage, snapshot.Local}, {state.SessionStorage, snapshot.Session}} {
		if prior, ok := item.target[origin]; ok && !maps.Equal(prior, item.source) {
			return fmt.Errorf("open tabs have conflicting storage for one origin; select a single account/tab and retry")
		}
		item.target[origin] = item.source
	}
	return readTargetOPFS(&c, world, state)
}

// readTargetOPFS reads the page's allowed OPFS files (authOPFSFiles), once per
// origin: every tab of an origin shares its file system.
func readTargetOPFS(c *cdpConnection, world pageWorld, state *State) error {
	origin := world.origin
	entries := authOPFSFiles[origin]
	if len(entries) == 0 {
		return nil
	}
	if _, read := state.OPFS[origin]; read || state.opfsLeftOut[origin] {
		return nil
	}
	args := make([]map[string]string, len(entries))
	for i, entry := range entries {
		args[i] = map[string]string{"directory": entry.directory, "name": entry.name.String()}
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return err
	}
	expression := readOPFSScript + "(" + string(encoded) + ", " + strconv.Itoa(MaxOPFSFileBytes) + ")"
	value, ok, err := evaluateInPageWorld(c, world, expression, true)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the origin private file system is unavailable on a selected page")
	}
	var snapshot struct {
		Origin  string     `json:"origin"`
		Files   []OPFSFile `json:"files"`
		Skipped int        `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(value), &snapshot); err != nil {
		return fmt.Errorf("invalid origin private file system snapshot")
	}
	if snapshot.Origin != origin {
		return fmt.Errorf("selected page changed origin during sync; retry")
	}
	for _, file := range snapshot.Files {
		if !opfsPathAllowed(origin, file.Path) || file.Size < 0 || file.Size > MaxOPFSFileBytes {
			return fmt.Errorf("invalid origin private file system snapshot")
		}
	}
	state.OPFSSkipped += snapshot.Skipped
	if snapshot.Skipped > 0 {
		// Each origin sent replaces the profile's files for it: one with a file
		// left out is not sent, so the profile keeps the copy it holds.
		if state.opfsLeftOut == nil {
			state.opfsLeftOut = map[string]bool{}
		}
		state.opfsLeftOut[origin] = true
		return nil
	}
	state.OPFS[origin] = snapshot.Files
	return nil
}

// encoding/json replaces unpaired UTF-16 surrogates instead of returning an
// error. Reject them in the original JSON strings before that loses information.
func validJSONUnicode(raw string) bool {
	if !utf8.ValidString(raw) {
		return false
	}
	inString := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			inString = !inString
		} else if inString && raw[i] == '\\' {
			if i+1 >= len(raw) {
				return false
			}
			if raw[i+1] != 'u' {
				i++
				continue
			}
			if i+6 > len(raw) {
				return false
			}
			unit, err := strconv.ParseUint(raw[i+2:i+6], 16, 16)
			if err != nil || unit >= 0xdc00 && unit <= 0xdfff {
				return false
			}
			if unit >= 0xd800 && unit <= 0xdbff {
				if i+12 > len(raw) || raw[i+6:i+8] != `\u` {
					return false
				}
				low, err := strconv.ParseUint(raw[i+8:i+12], 16, 16)
				if err != nil || low < 0xdc00 || low > 0xdfff {
					return false
				}
				i += 6
			}
			i += 5
		}
	}
	return true
}
