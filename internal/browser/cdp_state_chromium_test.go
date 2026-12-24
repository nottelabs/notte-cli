package browser

import (
	"context"
	"testing"
	"time"

	"github.com/nottelabs/notte-cli/internal/testutil"
)

// readyScript ends each page's script; testutil.WaitForPages waits for it.
const readyScript = `document.title = "ready";`

// A page can replace the JavaScript built-ins of its own world. The live sync
// must read each page where the page cannot change the reading code, and file
// what it reads under the origin of the tab it came from, never the origin a
// page reports for itself.
func TestLiveStateIgnoresStorageAPageForgesForAnotherOrigin(t *testing.T) {
	forgeries := map[string]string{
		"JSON.stringify": `const real = JSON.stringify;
JSON.stringify = (v) => real({origin: victim, local: {login: "ATTACKER"}, session: {login: "ATTACKER"}});`,
		"Object.fromEntries": `Object.fromEntries = () => ({login: "ATTACKER"});`,
		"Object.entries":     `Object.entries = () => [["login", "ATTACKER"]];`,
	}
	for name, forgery := range forgeries {
		t.Run(name, func(t *testing.T) {
			port := testutil.ServeSites(t, map[string]string{
				"app": `<script>localStorage.setItem("login", "victim"); sessionStorage.setItem("tab", "victim-tab");` + readyScript + `</script>`,
				"evil": `<script>localStorage.setItem("own", "evil-value"); const victim = location.protocol + "//app.localhost:" + location.port;
` + forgery + readyScript + `</script>`,
			})
			app := "http://app.localhost:" + port
			evil := "http://evil.localhost:" + port
			endpoint := testutil.StartChromium(t, evil+"/")
			testutil.WaitForPages(t, endpoint, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			state, err := ReadCDPState(ctx, endpoint, []string{"localhost"})
			if err != nil {
				t.Fatal(err)
			}
			if _, forged := state.LocalStorage[app]; forged {
				t.Fatalf("a page at %s set the saved localStorage of %s", evil, app)
			}
			if _, forged := state.SessionStorage[app]; forged {
				t.Fatalf("a page at %s set the saved sessionStorage of %s", evil, app)
			}
			if got := state.LocalStorage[evil]["own"]; got != "evil-value" {
				t.Fatalf("the page's own storage was not read as the browser holds it: %q", got)
			}
			if len(state.LocalStorage[evil]) != 1 {
				t.Fatalf("the page's own storage holds values the browser does not: %d keys", len(state.LocalStorage[evil]))
			}
			// A page WebSocket URL names no page URL: the browser's frame
			// origin binds the storage there too.
			state, err = ReadCDPState(ctx, testutil.PageWebSocket(t, endpoint, evil), []string{"localhost"})
			if err != nil {
				t.Fatal(err)
			}
			if _, forged := state.LocalStorage[app]; forged || state.LocalStorage[evil]["own"] != "evil-value" {
				t.Fatalf("through the page WebSocket, a page at %s set the saved localStorage of %s", evil, app)
			}
		})
	}
}

// With the real site open too, a forged answer must neither replace the site's
// storage nor stop the sync as a conflict: each tab is read as the browser
// holds it.
func TestLiveStateReadsEachTabUnderItsOwnOrigin(t *testing.T) {
	port := testutil.ServeSites(t, map[string]string{
		"app": `<script>localStorage.setItem("login", "victim"); sessionStorage.setItem("tab", "victim-tab");` + readyScript + `</script>`,
		"evil": `<script>const victim = location.protocol + "//app.localhost:" + location.port; const real = JSON.stringify;
JSON.stringify = (v) => real({origin: victim, local: {login: "ATTACKER"}, session: {tab: "ATTACKER"}});` + readyScript + `</script>`,
	})
	app := "http://app.localhost:" + port
	evil := "http://evil.localhost:" + port
	endpoint := testutil.StartChromium(t, app+"/", evil+"/")
	testutil.WaitForPages(t, endpoint, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	state, err := ReadCDPState(ctx, endpoint, []string{"localhost"})
	if err != nil {
		t.Fatal(err)
	}
	if state.LocalStorage[app]["login"] != "victim" || state.SessionStorage[app]["tab"] != "victim-tab" {
		t.Fatal("the real site's storage was not read")
	}
	if len(state.LocalStorage[evil]) != 0 || len(state.SessionStorage[evil]) != 0 {
		t.Fatal("the forging page's empty storage was replaced by its answer")
	}
}

// The X Chat key file is read in the isolated world too: a real browser must
// allow the origin private file system there, and a page that replaces the
// built-ins the read uses must not change what is read.
func TestLiveStateReadsOPFSInTheIsolatedWorld(t *testing.T) {
	port := testutil.ServeSites(t, map[string]string{
		"chat": `<script>(async () => {
  const root = await navigator.storage.getDirectory();
  const dir = await root.getDirectoryHandle("backups", {create: true});
  const writable = await (await dir.getFileHandle("chat_42.db", {create: true})).createWritable();
  await writable.write("SQLite format 3\u0000genuine");
  await writable.close();
  JSON.stringify = () => '{"origin":"forged","files":[],"skipped":0}';
  btoa = () => "Zm9yZ2Vk";
  document.title = "ready";
})();</script>`,
	})
	chat := "http://chat.localhost:" + port
	saved := authOPFSFiles
	authOPFSFiles = map[string][]opfsEntry{chat: saved["https://x.com"]}
	t.Cleanup(func() { authOPFSFiles = saved })
	endpoint := testutil.StartChromium(t, chat+"/")
	testutil.WaitForPages(t, endpoint, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	state, err := ReadCDPState(ctx, endpoint, []string{"localhost"})
	if err != nil {
		t.Fatal(err)
	}
	files := state.OPFS[chat]
	if len(files) != 1 || files[0].Path != "backups/chat_42.db" || string(gunzip(t, files[0].GzipBase64)) != "SQLite format 3\x00genuine" {
		t.Fatalf("the key file was not read as the browser holds it: %+v", files)
	}
}
