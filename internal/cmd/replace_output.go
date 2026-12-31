package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// writeFileReplacing writes data to path, a name the user chose (--path), as
// a new file readable and writable by the user only. The name may already
// exist in a folder someone else prepared, such as a cloned repository or a
// shared job folder, and be a symlink to a file elsewhere: writing to it by
// name would follow the link and replace that other file. The data goes to a
// new file next to it instead, which then replaces the entry itself: a
// symlink is replaced, never followed, and a regular file is still
// overwritten. A failed write leaves the name as it was.
func writeFileReplacing(path string, data []byte) error {
	name := filepath.Base(path)
	if name == "." || name == ".." || name == string(filepath.Separator) ||
		strings.HasSuffix(path, "/") || strings.HasSuffix(path, string(filepath.Separator)) {
		return &os.PathError{Op: "write", Path: path, Err: syscall.EISDIR}
	}
	// The temporary file and the name it replaces are in the same folder.
	directory := filepath.Dir(path)
	// os.CreateTemp picks a random name, creates it exclusively (never
	// through an existing entry) and with mode 0600.
	temporary, err := os.CreateTemp(directory, ".notte-*.part")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return err
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return err
	}
	if err := os.Rename(temporaryPath, filepath.Join(directory, name)); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}
