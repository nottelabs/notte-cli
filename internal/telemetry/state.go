//go:build !js

package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"github.com/nottelabs/notte-cli/internal/config"
)

// stateFile keeps, in the CLI's config directory, whether the first-run notice
// was shown and the random ID that lets Sentry count how many installs hit an
// issue. The ID is generated here, never derived from the API key or the machine.
const stateFile = "telemetry.json"

type state struct {
	InstallID   string `json:"install_id,omitempty"`
	NoticeShown bool   `json:"notice_shown,omitempty"`
}

func statePath() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, stateFile), nil
}

func loadState() state {
	var s state
	path, err := statePath()
	if err != nil {
		return s
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	_ = json.Unmarshal(raw, &s)
	return s
}

func saveState(s state) {
	path, err := statePath()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0o600)
}

// installID returns the saved install ID, creating it on first use. Empty if
// it cannot be saved, so a read-only home does not mint a new ID every run.
func installID() string {
	s := loadState()
	if s.InstallID != "" {
		return s.InstallID
	}
	s.InstallID = uuid.NewString()
	saveState(s)
	if loadState().InstallID != s.InstallID {
		return ""
	}
	return s.InstallID
}
