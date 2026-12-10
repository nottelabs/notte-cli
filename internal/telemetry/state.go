//go:build !js

package telemetry

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/nottelabs/notte-cli/internal/config"
)

// Two files in the CLI's config directory, each written once and never
// changed, so CLI processes running in parallel cannot lose or mix them:
//
//   - telemetry_id: the random ID that lets Sentry count how many installs hit
//     an issue. It is generated here, never derived from the API key or the
//     machine.
//   - telemetry_notice: present once the first-run notice was shown.
const (
	idFile     = "telemetry_id"
	noticeFile = "telemetry_notice"
)

func statePath(name string) (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// createOnce writes content to the config file name unless it exists. The
// file appears complete or not at all, and when several processes race,
// exactly one reports created.
func createOnce(name string, content []byte) (created bool, err error) {
	path, err := statePath(name)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), name+".tmp-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(content)
	if closeErr := tmp.Close(); writeErr != nil || closeErr != nil {
		return false, errors.Join(writeErr, closeErr)
	}
	// A hard link publishes the finished file under its name, failing if
	// another process got there first.
	err = os.Link(tmp.Name(), path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	// A file system without hard links: an exclusive create still lets only
	// one process win, though a reader may then briefly see it empty.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, writeErr = f.Write(content)
	return true, errors.Join(writeErr, f.Close())
}

func exists(name string) bool {
	path, err := statePath(name)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

func readID() string {
	path, err := statePath(idFile)
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(raw))
	if uuid.Validate(id) != nil {
		return ""
	}
	return id
}

// installID returns the saved install ID, creating it on first use. Empty if
// it cannot be saved, so a read-only home does not mint a new ID every run.
func installID() string {
	if id := readID(); id != "" {
		return id
	}
	_, _ = createOnce(idFile, []byte(uuid.NewString()))
	return readID()
}

// claimNotice reports whether this process is the one to show the notice:
// the first to record it. It is false when the record cannot be written, so
// a read-only home does not show it on every run.
func claimNotice() bool {
	if exists(noticeFile) {
		return false
	}
	created, err := createOnce(noticeFile, nil)
	return created && err == nil
}
