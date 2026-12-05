package cmd

import (
	"encoding/json"
	"testing"

	"github.com/nottelabs/notte-cli/internal/browser"
)

func TestStateUploadCarriesXChatKeyFiles(t *testing.T) {
	file := browser.OPFSFile{Path: "backups/chat_1466.db", Size: 3, GzipBase64: "H4sIAAAAAAAC/2NkYgYAHYC8VQMAAAA="}
	state := browser.State{OPFS: map[string][]browser.OPFSFile{"https://x.com": {file}}}
	if !needsStateImport(state, nil, false) {
		t.Fatal("a sync with only key files must use the state import")
	}
	raw, err := json.Marshal(buildStateUpload(state, nil, nil, "replace", false))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		OPFS map[string][]map[string]any `json:"opfs"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	got := body.OPFS["https://x.com"]
	if len(got) != 1 || got[0]["path"] != file.Path || got[0]["size"] != float64(3) || got[0]["gzip_base64"] != file.GzipBase64 {
		t.Fatalf("upload body opfs = %v", body.OPFS)
	}
	// Without key files the field is left out, as older servers expect.
	raw, _ = json.Marshal(buildStateUpload(browser.State{}, nil, nil, "replace", false))
	var plain map[string]any
	_ = json.Unmarshal(raw, &plain)
	if _, present := plain["opfs"]; present {
		t.Fatal("an upload without key files sent opfs")
	}
}
