//go:build !js

package browser

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/syndtr/goleveldb/leveldb"
)

// Chromium keeps an origin's private file system as plain files under
// "File System/<dir>/t/". Two LevelDB indexes name them:
//
//   - "File System/Origins" maps "ORIGIN:<scheme>_<host>_<port>" (port 0 for
//     the default one) to the origin's <dir>.
//   - "<dir>/t/Paths" maps "CHILD_OF:<parent id>:<name>" to an entry's id, and
//     the id to a base::Pickle of the entry: parent id (int64), data path
//     (string, empty for a directory; relative to "<dir>/t"), name (string)
//     and modification time (int64). The root directory is id 0.
//
// The site replaces a file by writing a new one and moving it over the old, so
// its data path changes on every save; it is always read through the index.

// opfsStorageIdentifier is Chromium's identifier for a first-party origin.
func opfsStorageIdentifier(origin string) (string, bool) {
	scheme, host, ok := strings.Cut(origin, "://")
	if !ok || (scheme != "http" && scheme != "https") || host == "" {
		return "", false
	}
	port := "0"
	if h, p, found := strings.Cut(host, ":"); found {
		host, port = h, p
	}
	return scheme + "_" + host + "_" + port, true
}

// readChromiumOPFS reads the allowed OPFS files (authOPFSFiles) of the
// origins within domains. A file over MaxOPFSFileBytes is counted in skipped,
// not read.
func (p Profile) readChromiumOPFS(domains []string) (map[string][]OPFSFile, int, error) {
	out := map[string][]OPFSFile{}
	root := filepath.Join(p.path, "File System")
	origins := opfsOrigins(domains)
	if len(origins) == 0 {
		return out, 0, nil
	}
	if _, err := os.Stat(filepath.Join(root, "Origins")); os.IsNotExist(err) {
		return out, 0, nil
	} else if err != nil {
		return nil, 0, fmt.Errorf("could not inspect the origin private file system")
	}
	index, cleanup, err := openLevelDBSnapshot(filepath.Join(root, "Origins"), "origin private file system", 64*1024*1024)
	if err != nil {
		return nil, 0, err
	}
	defer cleanup()
	skipped := 0
	for _, origin := range origins {
		identifier, ok := opfsStorageIdentifier(origin)
		if !ok {
			continue
		}
		dir, err := index.Get([]byte("ORIGIN:"+identifier), nil)
		if err == leveldb.ErrNotFound {
			continue
		}
		if err != nil {
			return nil, 0, fmt.Errorf("could not read the origin private file system index")
		}
		name := string(dir)
		if name == "" || strings.ContainsAny(name, `/\.`) {
			return nil, 0, fmt.Errorf("unsupported origin private file system index")
		}
		files, originSkipped, err := readOPFSOrigin(filepath.Join(root, name, "t"), origin)
		if err != nil {
			return nil, 0, err
		}
		skipped += originSkipped
		// Each origin sent replaces the profile's files for it: one with a file
		// left out is not sent, so the profile keeps the copy it holds.
		if originSkipped == 0 && len(files) > 0 {
			out[origin] = files
		}
	}
	return out, skipped, nil
}

func readOPFSOrigin(dir, origin string) ([]OPFSFile, int, error) {
	if _, err := os.Stat(filepath.Join(dir, "Paths")); os.IsNotExist(err) {
		return nil, 0, nil
	}
	paths, cleanup, err := openLevelDBSnapshot(filepath.Join(dir, "Paths"), "origin private file system", 64*1024*1024)
	if err != nil {
		return nil, 0, err
	}
	defer cleanup()
	var files []OPFSFile
	skipped := 0
	for _, entry := range authOPFSFiles[origin] {
		parent := "0"
		found := true
		for _, part := range strings.Split(entry.directory, "/") {
			id, err := paths.Get([]byte("CHILD_OF:"+parent+":"+part), nil)
			if err == leveldb.ErrNotFound {
				found = false
				break
			}
			if err != nil {
				return nil, 0, fmt.Errorf("could not read the origin private file system index")
			}
			parent = string(id)
		}
		if !found {
			continue
		}
		prefix := []byte("CHILD_OF:" + parent + ":")
		iter := paths.NewIterator(nil, nil)
		for ok := iter.Seek(prefix); ok && strings.HasPrefix(string(iter.Key()), string(prefix)); ok = iter.Next() {
			name := string(iter.Key()[len(prefix):])
			if !entry.name.MatchString(name) {
				continue
			}
			record, err := paths.Get(iter.Value(), nil)
			if err != nil {
				iter.Release()
				return nil, 0, fmt.Errorf("could not read the origin private file system index")
			}
			dataPath, err := opfsDataPath(record)
			if err != nil || dataPath == "" {
				iter.Release()
				return nil, 0, fmt.Errorf("unsupported origin private file system entry")
			}
			data, tooLarge, err := readOPFSData(dir, dataPath)
			if err != nil {
				iter.Release()
				return nil, 0, err
			}
			if tooLarge {
				skipped++
				continue
			}
			file, err := encodeOPFSFile(entry.directory+"/"+name, data)
			if err != nil {
				iter.Release()
				return nil, 0, err
			}
			files = append(files, file)
		}
		err := iter.Error()
		iter.Release()
		if err != nil {
			return nil, 0, fmt.Errorf("origin private file system index is corrupt; nothing was uploaded")
		}
	}
	return files, skipped, nil
}

// opfsDataPath is the data path of a Paths entry (a base::Pickle: a uint32
// payload size, then 4-byte aligned fields).
func opfsDataPath(record []byte) (string, error) {
	if len(record) < 4 || int(binary.LittleEndian.Uint32(record)) != len(record)-4 {
		return "", fmt.Errorf("bad pickle")
	}
	payload := record[4:]
	if len(payload) < 12 {
		return "", fmt.Errorf("bad pickle")
	}
	length := int(int32(binary.LittleEndian.Uint32(payload[8:12])))
	if length < 0 || 12+length > len(payload) {
		return "", fmt.Errorf("bad pickle")
	}
	path := string(payload[12 : 12+length])
	// Chromium's own layout: "<2 digits>/<8 digits>".
	if path != "" && !validOPFSDataPath(path) {
		return "", fmt.Errorf("unexpected data path")
	}
	return path, nil
}

func validOPFSDataPath(path string) bool {
	dir, file, ok := strings.Cut(path, "/")
	if !ok || len(dir) == 0 || len(file) == 0 {
		return false
	}
	for _, part := range []string{dir, file} {
		if _, err := strconv.ParseUint(part, 10, 64); err != nil {
			return false
		}
	}
	return true
}

func readOPFSData(dir, dataPath string) ([]byte, bool, error) {
	changed := fmt.Errorf("origin private file system changed while being read; close the browser and retry")
	file, err := os.Open(filepath.Join(dir, filepath.FromSlash(dataPath)))
	if err != nil {
		return nil, false, changed
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, false, changed
	}
	if info.Size() > MaxOPFSFileBytes {
		return nil, true, nil
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxOPFSFileBytes+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, false, changed
	}
	return data, false, nil
}
