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
