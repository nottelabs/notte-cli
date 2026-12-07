package browser

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/golang/snappy"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/journal"
	"github.com/syndtr/goleveldb/leveldb/opt"
	"github.com/syndtr/goleveldb/leveldb/util"
)

func encodedUTF16(value string) []byte {
	units := utf16.Encode([]rune(value))
	out := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[i*2:], u)
	}
	return out
}
func chromeText(value string) []byte { return append([]byte{0}, encodedUTF16(value)...) }
func localStorageProfile(t *testing.T) (Profile, *leveldb.DB) {
	t.Helper()
	profile := Profile{Dir: "Default", Name: "Synthetic", path: t.TempDir()}
	dir := filepath.Join(profile.path, "Local Storage", "leveldb")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := leveldb.OpenFile(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return profile, db
}

func putStorage(t *testing.T, db *leveldb.DB, origin, key, value string) {
	t.Helper()
	rawKey := append([]byte("_"+origin+"\x00"), chromeText(key)...)
	if err := db.Put(rawKey, chromeText(value), nil); err != nil {
		t.Fatal(err)
	}
}

func TestStorageOnlyProfileIncludesBlueskyLogin(t *testing.T) {
	p, db := localStorageProfile(t)
	value := `{"session":{"accounts":[{"accessJwt":"synthetic-access","refreshJwt":"synthetic-refresh"}]}}`
	putStorage(t, db, "https://bsky.app", "BSKY_STORAGE", value)
	putStorage(t, db, "https://unrelated.test", "secret", "excluded")
	putStorage(t, db, "https://evilbsky.app", "secret", "excluded")
	putStorage(t, db, "https://bsky.app^0https://other.test", "partitioned", "excluded")
	state, err := p.ReadState([]string{"bsky.app"})
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Cookies) != 0 || len(state.LocalStorage) != 1 || state.LocalStorage["https://bsky.app"]["BSKY_STORAGE"] != value {
		t.Fatal("storage-only login was lost or domain filtering failed")
	}
}

func TestChromiumSnapshotReadsLiveWALAndLatestValues(t *testing.T) {
	p, db := localStorageProfile(t)
	for i := 0; i < 100; i++ {
		putStorage(t, db, "https://bsky.app", "login", strings.Repeat("x", i))
	}
	putStorage(t, db, "https://bsky.app", "gone", "old")
	if err := db.Delete(append([]byte("_https://bsky.app\x00"), chromeText("gone")...), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		state, err := p.ReadState(nil)
		if err != nil {
			t.Fatal(err)
		}
		if state.LocalStorage["https://bsky.app"]["login"] != strings.Repeat("x", 99) {
			t.Fatal("stale WAL state")
		}
		if _, ok := state.LocalStorage["https://bsky.app"]["gone"]; ok {
			t.Fatal("deleted value was resurrected")
		}
	}
	if err := db.Put([]byte("still-open"), []byte("yes"), nil); err != nil {
		t.Fatal("reader modified or locked the original profile")
	}
}

func TestChromeStringEncodings(t *testing.T) {
	for _, value := range []string{"", "ascii", "éàø", "日本語", "🔐\x00\n</script>"} {
		decoded, err := decodeChromeString(chromeText(value))
		if err != nil || decoded != value {
			t.Fatalf("UTF-16 roundtrip: %v", err)
		}
	}
	decoded, err := decodeChromeString([]byte{1, 0xe9, 0xff})
	if err != nil || decoded != "éÿ" {
		t.Fatal("Chromium Latin-1 was decoded as UTF-8")
	}
	for _, bad := range [][]byte{nil, {2, 1}, {0, 1}, {0, 0, 0xd8}, {0, 0, 0xdc}} {
		if _, err := decodeChromeString(bad); err == nil {
			t.Fatal("invalid string accepted")
		}
	}
}

func TestStorageCorruptionAndSizeFailBeforeUpload(t *testing.T) {
	p, db := localStorageProfile(t)
	if err := db.Put(append([]byte("_https://bsky.app\x00"), chromeText("key")...), []byte{9}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ReadState([]string{"bsky.app"}); err == nil {
		t.Fatal("corrupt selected value accepted")
	}
	if _, err := p.ReadState([]string{"unrelated.test"}); err != nil {
		t.Fatal("unselected corrupt value must not block scoped sync")
	}
	putStorage(t, db, "https://bsky.app", "key", strings.Repeat("x", MaxStateBytes+1))
	if _, err := p.ReadState(nil); err == nil {
		t.Fatal("oversized storage accepted")
	}
}

func TestFirefoxStorageFormats(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		for _, conversion := range []int{0, 1} {
			t.Run(strings.Join([]string{string(rune('0' + conversion)), map[bool]string{false: "plain", true: "snappy"}[compressed]}, "-"), func(t *testing.T) {
				p := Profile{Browser: Browser{kind: firefoxKind}, path: t.TempDir()}
				dir := filepath.Join(p.path, "storage", "default", "https+++bsky.app", "ls")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				db, err := sql.Open("sqlite", filepath.Join(dir, "data.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = db.Close() }()
				for _, stmt := range []string{`CREATE TABLE database(origin TEXT)`, `INSERT INTO database VALUES('https://bsky.app')`, `CREATE TABLE data(key TEXT, conversion_type INTEGER, compression_type INTEGER, value BLOB)`} {
					if _, err := db.Exec(stmt); err != nil {
						t.Fatal(err)
					}
				}
				value := `{"token":"synthetic-🔐"}`
				raw := []byte(value)
				if conversion == 0 {
					raw = encodedUTF16(value)
				}
				compression := 0
				if compressed {
					raw = snappy.Encode(nil, raw)
					compression = 1
				}
				if _, err := db.Exec(`INSERT INTO data VALUES(?,?,?,?)`, "BSKY_STORAGE", conversion, compression, raw); err != nil {
					t.Fatal(err)
				}
				state, err := p.ReadState([]string{"bsky.app"})
				if err != nil {
					t.Fatal(err)
				}
				if state.LocalStorage["https://bsky.app"]["BSKY_STORAGE"] != value {
					t.Fatal("Firefox login changed during decoding")
				}
			})
		}
	}
}

func FuzzChromeStringRoundTrip(f *testing.F) {
	for _, s := range []string{"", "token", "日本語🔐", "\x00\n\""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, value string) {
		raw := chromeText(value)
		decoded, err := decodeChromeString(raw)
		if err != nil {
			t.Fatal(err)
		}
		if decoded != string([]rune(value)) {
			t.Fatal("UTF-16 value changed")
		}
	})
}

func TestFirefoxLegacyLSNGStorage(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		p := Profile{Browser: Browser{kind: firefoxKind}, path: t.TempDir()}
		dir := filepath.Join(p.path, "storage", "default", "https+++bsky.app", "ls")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", filepath.Join(dir, "data.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		value := []byte("synthetic-legacy-🔐")
		compression := 0
		if compressed {
			value = snappy.Encode(nil, value)
			compression = 1
		}
		for _, statement := range []string{`CREATE TABLE database(origin TEXT)`, `INSERT INTO database VALUES('https://bsky.app')`, `CREATE TABLE data(key TEXT, compressed INTEGER, value BLOB)`} {
			if _, err := db.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec(`INSERT INTO data VALUES(?,?,?)`, "login", compression, value); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		state, err := p.ReadState([]string{"bsky.app"})
		if err != nil || state.LocalStorage["https://bsky.app"]["login"] != "synthetic-legacy-🔐" {
			t.Fatal("legacy Firefox state changed", err)
		}
	}
}

func TestFirefoxScopedSyncSkipsUnrelatedCorruptDatabase(t *testing.T) {
	p := Profile{Browser: Browser{kind: firefoxKind}, path: t.TempDir()}
	dir := filepath.Join(p.path, "storage", "default", "https+++unrelated.test", "ls")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.sqlite"), []byte("broken database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ReadState([]string{"bsky.app"}); err != nil {
		t.Fatal("unrelated corrupt storage must not block scoped sync", err)
	}
	if _, err := p.ReadState([]string{"unrelated.test"}); err == nil {
		t.Fatal("selected corrupt storage must fail")
	}
}

func TestChromiumSnapshotDuringWritesAndCompaction(t *testing.T) {
	p, db := localStorageProfile(t)
	stop, started := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for version := 0; ; version++ {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			batch := new(leveldb.Batch)
			for _, key := range []string{"first", "second"} {
				rawKey := append([]byte("_https://bsky.app\x00"), chromeText(key)...)
				batch.Put(rawKey, chromeText(strconv.Itoa(version)+strings.Repeat("x", 4096)))
			}
			if err := db.Write(batch, &opt.WriteOptions{Sync: true}); err != nil {
				done <- err
				return
			}
			if version == 0 {
				close(started)
			}
			if version%4 == 0 {
				if err := db.CompactRange(util.Range{}); err != nil {
					done <- err
					return
				}
			}
			time.Sleep(time.Millisecond)
		}
	}()
	defer func() {
		close(stop)
		if err := <-done; err != nil {
			t.Error("fixture writer failed", err)
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture writer did not start")
	}
	for range 30 {
		state, err := p.ReadState([]string{"bsky.app"})
		if err != nil {
			if !strings.Contains(err.Error(), "local storage") {
				t.Fatal("unexpected snapshot error", err)
			}
			continue
		}
		values := state.LocalStorage["https://bsky.app"]
		if values["first"] == "" || values["first"] != values["second"] {
			t.Fatal("concurrent database copy returned an incomplete atomic write")
		}
	}
}

// Chromium reuses its log across restarts (reuse_logs), so the log can hold
// batches numbered below the manifest's last sequence. Those writes exist only
// in the log and must be read, not refused or skipped.
func TestChromiumSnapshotReadsReusedLogBelowManifestSequence(t *testing.T) {
	p, db := localStorageProfile(t)
	putStorage(t, db, "https://bsky.app", "login", "old")
	for i := 0; i < 50; i++ {
		putStorage(t, db, "https://bsky.app", "filler", strconv.Itoa(i))
	}
	if err := db.CompactRange(util.Range{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.path, "Local Storage", "leveldb")
	logs, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil || len(logs) == 0 {
		t.Fatal("fixture has no log", err)
	}
	sort.Strings(logs)
	batch := new(leveldb.Batch)
	batch.Put(append([]byte("_https://bsky.app\x00"), chromeText("login")...), chromeText("fresh"))
	batch.Put(append([]byte("_https://bsky.app\x00"), chromeText("only-in-log")...), chromeText("kept"))
	record := make([]byte, 12, 12+len(batch.Dump()))
	binary.LittleEndian.PutUint64(record, 1) // below the manifest's last sequence
	binary.LittleEndian.PutUint32(record[8:], uint32(batch.Len()))
	record = append(record, batch.Dump()...)
	var out bytes.Buffer
	writer := journal.NewWriter(&out)
	w, err := writer.Next()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(record); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logs[len(logs)-1], out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	state, err := p.ReadState([]string{"bsky.app"})
	if err != nil {
		t.Fatal(err)
	}
	values := state.LocalStorage["https://bsky.app"]
	if values["login"] != "fresh" || values["only-in-log"] != "kept" || values["filler"] != "49" {
		t.Fatalf("reused log was not applied over the tables: %v", values)
	}
}

// goleveldb ignores logs the manifest no longer selects, so a damaged leftover
// log must not block the read.
func TestChromiumSnapshotIgnoresObsoleteDamagedLog(t *testing.T) {
	p, db := localStorageProfile(t)
	putStorage(t, db, "https://bsky.app", "login", "kept")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.path, "Local Storage", "leveldb")
	reopened, err := leveldb.OpenFile(dir, nil) // moves to a new log
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	logs, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatal("fixture should hold one live log", logs, err)
	}
	live, err := strconv.ParseUint(strings.TrimSuffix(filepath.Base(logs[0]), ".log"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	obsolete := ""
	for num := live - 1; num > 0; num-- {
		matches, _ := filepath.Glob(filepath.Join(dir, fmt.Sprintf("*%06d*", num)))
		if len(matches) == 0 {
			obsolete = filepath.Join(dir, fmt.Sprintf("%06d.log", num))
			break
		}
	}
	if obsolete == "" {
		t.Fatal("fixture leaves no free number below the live log", live)
	}
	if err := os.WriteFile(obsolete, bytes.Repeat([]byte{0xff}, 64), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := p.ReadState([]string{"bsky.app"})
	if err != nil {
		t.Fatal(err)
	}
	if state.LocalStorage["https://bsky.app"]["login"] != "kept" {
		t.Fatal("value lost", state.LocalStorage)
	}
}
