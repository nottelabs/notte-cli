package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/nottelabs/notte-cli/internal/browser"
)

// The summary before the upload names every origin whose saved storage the
// upload replaces, not only how many there are.
func TestStorageSummaryNamesEachReplacedOrigin(t *testing.T) {
	orig := outputFormat
	outputFormat = "text"
	t.Cleanup(func() { outputFormat = orig })
	state := browser.State{
		LocalStorage:   map[string]map[string]string{"https://app.example": {"login": "secret-local"}, "https://blog.example": {}},
		SessionStorage: map[string]map[string]string{"https://app.example": {"tab": "secret-session"}},
		OPFS:           map[string][]browser.OPFSFile{"https://x.com": {{Path: "backups/chat_1.db"}}},
	}
	for i := range 14 {
		state.LocalStorage[fmt.Sprintf("https://site%02d.example", i)] = map[string]string{}
	}

	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	printStorageSummary(state)
	_ = w.Close()
	os.Stdout = oldStdout
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	out := buf.String()

	for _, want := range []string{
		"16 localStorage origins, 1 sessionStorage origins",
		"https://app.example", "localStorage, sessionStorage",
		"https://blog.example",
		"... and 5 more origins",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("summary is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret-") {
		t.Fatal("the summary printed a storage value")
	}
	kinds := storageOriginKinds(state)
	if len(kinds) != 17 || kinds[len(kinds)-1].Origin != "https://x.com" || kinds[len(kinds)-1].Kinds != "X Chat key files" {
		t.Fatalf("origins are not listed once each, sorted: %+v", kinds)
	}
}
