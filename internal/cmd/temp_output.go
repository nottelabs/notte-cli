package cmd

import "os"

// writePrivateTempFile writes data to a new file in the temp directory and
// returns its path. The shared temp directory is writable by every local user:
// a fixed name there could be pre-created, or planted as a symlink to a file
// of the user's, and then read or overwritten. os.CreateTemp picks a random
// name, creates it exclusively (never through an existing entry) and makes it
// readable by the user only.
func writePrivateTempFile(pattern string, data []byte) (string, error) {
	file, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}
	path := file.Name()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// writePrivateFile writes data to path, which the user named, readable and
// writable by the user only: screenshots and replays show what the session
// displayed. A new file is created with mode 0600 and an existing one is
// truncated and made 0600 too, since it would otherwise keep its mode.
func writePrivateFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
