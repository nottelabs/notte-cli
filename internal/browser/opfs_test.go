package browser

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/syndtr/goleveldb/leveldb"
)

// pickle writes a Paths entry as Chromium's SandboxDirectoryDatabase does: a
// base::Pickle of parent id, data path, name and modification time.
func pickle(parent int64, dataPath, name string) []byte {
	var payload bytes.Buffer
	_ = binary.Write(&payload, binary.LittleEndian, parent)
	for _, s := range []string{dataPath, name} {
		_ = binary.Write(&payload, binary.LittleEndian, int32(len(s)))
		payload.WriteString(s)
		for payload.Len()%4 != 0 {
			payload.WriteByte(0)
		}
	}
	_ = binary.Write(&payload, binary.LittleEndian, int64(13440885060731999))
	out := make([]byte, 4, 4+payload.Len())
	binary.LittleEndian.PutUint32(out, uint32(payload.Len()))
	return append(out, payload.Bytes()...)
}

type opfsFixture struct {
	profile Profile
	root    string
}

// newOPFSProfile lays out a Chromium profile's origin private file system for
// origin "https://x.com" in directory 000, as Chrome 158 writes it.
func newOPFSProfile(t *testing.T) opfsFixture {
	t.Helper()
	profile := Profile{Dir: "Default", Name: "Synthetic", path: t.TempDir()}
	root := filepath.Join(profile.path, "File System")
	origins, err := leveldb.OpenFile(filepath.Join(root, "Origins"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := origins.Put([]byte("ORIGIN:https_x.com_0"), []byte("000"), nil); err != nil {
		t.Fatal(err)
	}
	if err := origins.Put([]byte("ORIGIN:https_other.example_0"), []byte("001"), nil); err != nil {
		t.Fatal(err)
	}
	if err := origins.Close(); err != nil {
		t.Fatal(err)
	}
	return opfsFixture{profile: profile, root: root}
}

// writeOrigin writes dir's Paths index and data files: entries maps a path
// ("backups/chat_1.db") to its bytes; directories are made as needed.
func (f opfsFixture) writeOrigin(t *testing.T, dir string, entries map[string][]byte) {
	t.Helper()
	base := filepath.Join(f.root, dir, "t")
	paths, err := leveldb.OpenFile(filepath.Join(base, "Paths"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = paths.Close() }()
	next := int64(1)
	dirs := map[string]int64{"": 0}
	put := func(key string, value []byte) {
		if err := paths.Put([]byte(key), value, nil); err != nil {
			t.Fatal(err)
		}
	}
	put("0", pickle(0, "", ""))
	for path, data := range entries {
		parts := strings.Split(path, "/")
		parent := int64(0)
		for i, part := range parts[:len(parts)-1] {
			key := strings.Join(parts[:i+1], "/")
			id, ok := dirs[key]
			if !ok {
				id = next
				next++
				dirs[key] = id
				put("CHILD_OF:"+strconv.FormatInt(parent, 10)+":"+part, []byte(strconv.FormatInt(id, 10)))
				put(strconv.FormatInt(id, 10), pickle(parent, "", part))
			}
			parent = id
		}
		id := next
		next++
		dataPath := "00/" + strings.Repeat("0", 7) + strconv.FormatInt(id, 10)
		name := parts[len(parts)-1]
		put("CHILD_OF:"+strconv.FormatInt(parent, 10)+":"+name, []byte(strconv.FormatInt(id, 10)))
		put(strconv.FormatInt(id, 10), pickle(parent, dataPath, name))
		if err := os.MkdirAll(filepath.Join(base, "00"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, filepath.FromSlash(dataPath)), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func gunzip(t *testing.T, encoded string) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestChromiumOPFSReadsOnlyXChatsKeyFile(t *testing.T) {
	f := newOPFSProfile(t)
	key := append([]byte("SQLite format 3\x00"), make([]byte, 100_000)...)
	f.writeOrigin(t, "000", map[string][]byte{
		"backups/chat_1466.db":  key,
		"backups/other.db":      []byte("cache"),
		"dm-dev-logs/log.txt":   []byte("log"),
		"chat_1466.db":          []byte("not in backups"),
		"backups/chat_1466.wal": []byte("wal"),
	})
	f.writeOrigin(t, "001", map[string][]byte{"backups/chat_1.db": []byte("other origin")})

	opfs, skipped, err := f.profile.readChromiumOPFS(nil)
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(opfs) != 1 || len(opfs["https://x.com"]) != 1 {
		t.Fatalf("read %v (skipped %d), want only x.com's key file", opfs, skipped)
	}
	file := opfs["https://x.com"][0]
	if file.Path != "backups/chat_1466.db" || file.Size != int64(len(key)) || !bytes.Equal(gunzip(t, file.GzipBase64), key) {
		t.Fatalf("key file %s (%d bytes) does not round-trip", file.Path, file.Size)
	}
	// gzip of a mostly empty SQLite file is small, and the API checks its prefix.
	if !strings.HasPrefix(file.GzipBase64, "H4sI") || len(file.GzipBase64) > len(key)/20 {
		t.Fatalf("unexpected encoding: %d characters", len(file.GzipBase64))
	}
}

func TestChromiumOPFSFollowsDomainsAndSkipsOversizedFiles(t *testing.T) {
	f := newOPFSProfile(t)
	// The oversized file leaves the whole origin out: sending only the other
	// would replace the profile's copy of both.
	f.writeOrigin(t, "000", map[string][]byte{"backups/chat_1.db": make([]byte, MaxOPFSFileBytes+1), "backups/chat_2.db": []byte("key")})

	opfs, skipped, err := f.profile.readChromiumOPFS([]string{"bsky.app"})
	if err != nil || len(opfs) != 0 || skipped != 0 {
		t.Fatalf("a sync scoped to other domains read %v (%d skipped, %v)", opfs, skipped, err)
	}
	opfs, skipped, err = f.profile.readChromiumOPFS([]string{"x.com"})
	if err != nil || len(opfs) != 0 || skipped != 1 {
		t.Fatalf("oversized file: read %v (%d skipped, %v), want it left out and counted", opfs, skipped, err)
	}
}

func TestChromiumOPFSWithoutFileSystemIsEmpty(t *testing.T) {
	profile := Profile{Dir: "Default", Name: "Synthetic", path: t.TempDir()}
	opfs, skipped, err := profile.readChromiumOPFS(nil)
	if err != nil || len(opfs) != 0 || skipped != 0 {
		t.Fatalf("read %v (%d, %v) from a profile without OPFS", opfs, skipped, err)
	}
	f := newOPFSProfile(t)
	opfs, _, err = f.profile.readChromiumOPFS(nil)
	if err != nil || len(opfs) != 0 {
		t.Fatalf("an origin without a Paths index read %v (%v)", opfs, err)
	}
}

func TestChromiumOPFSRefusesAMissingDataFile(t *testing.T) {
	f := newOPFSProfile(t)
	f.writeOrigin(t, "000", map[string][]byte{"backups/chat_1.db": []byte("key")})
	if err := os.RemoveAll(filepath.Join(f.root, "000", "t", "00")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.profile.readChromiumOPFS(nil); err == nil || !strings.Contains(err.Error(), "changed while being read") {
		t.Fatalf("a file replaced during the read gave %v", err)
	}
}

func TestOPFSDataPathParsesChromiumPickles(t *testing.T) {
	path, err := opfsDataPath(pickle(2, "00/00000009", "chat_1466682624609558528.db"))
	if err != nil || path != "00/00000009" {
		t.Fatalf("data path %q (%v)", path, err)
	}
	if path, err := opfsDataPath(pickle(0, "", "backups")); err != nil || path != "" {
		t.Fatalf("a directory gave %q (%v)", path, err)
	}
	for _, bad := range [][]byte{nil, {1, 0, 0, 0}, pickle(2, "../../etc/passwd", "x"), pickle(2, "00/abc", "x")} {
		if _, err := opfsDataPath(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestOPFSStorageIdentifier(t *testing.T) {
	for origin, want := range map[string]string{"https://x.com": "https_x.com_0", "http://localhost:8080": "http_localhost_8080"} {
		if got, ok := opfsStorageIdentifier(origin); !ok || got != want {
			t.Fatalf("%s: %q, want %q", origin, got, want)
		}
	}
}
