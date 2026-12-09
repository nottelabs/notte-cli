//go:build !js

package browser

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// untarProfile extracts a testdata archive into a profile directory, keeping
// its folders.
func untarProfile(t *testing.T, archive, dir string) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "firefox", archive))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag != tar.TypeReg || strings.Contains(header.Name, "..") {
			continue
		}
		path := filepath.Join(dir, filepath.FromSlash(header.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, reader); err != nil {
			t.Fatal(err)
		}
		_ = out.Close()
	}
}

// writeFirefoxOrigin writes one origin's storage in Firefox's LSNG layout,
// uncompressed UTF-8 values.
func writeFirefoxOrigin(t *testing.T, profile, origin string, items map[string]string) {
	t.Helper()
	dir := filepath.Join(profile, "storage", "default", strings.ReplaceAll(strings.Replace(origin, "://", "+++", 1), ":", "+"), "ls")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "data.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	usage := 0
	for k, v := range items {
		usage += len(k) + len(v)
	}
	for _, stmt := range []string{
		`CREATE TABLE database(origin TEXT NOT NULL, usage INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE data(key TEXT PRIMARY KEY, utf16_length INTEGER, conversion_type INTEGER, compression_type INTEGER, last_access_time INTEGER, value BLOB)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO database VALUES(?, ?)`, origin, usage); err != nil {
		t.Fatal(err)
	}
	for k, v := range items {
		if _, err := db.Exec(`INSERT INTO data VALUES(?, ?, 1, 0, 0, ?)`, k, len(v), []byte(v)); err != nil {
			t.Fatal(err)
		}
	}
}

// localStorage written by Firefox on three sites, 10.4 MB together: the error
// lists every site, largest first, and --domain brings it under the limit.
func TestFirefoxStateTooLargeListsLargestSites(t *testing.T) {
	p := Profile{Browser: firefoxBrowser(t), Dir: "large", Name: "large", path: t.TempDir()}
	untarProfile(t, "large-storage.tgz", p.path)

	_, err := p.ReadState(nil)
	var tooLarge *StateTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("ReadState error = %v, want a StateTooLargeError", err)
	}
	var sites []string
	for _, s := range tooLarge.Largest {
		sites = append(sites, s.Site)
	}
	if got, want := strings.Join(sites, " "), "http://localhost:43725 http://127.0.0.1:43725 http://[::1]:43725"; got != want {
		t.Fatalf("largest sites %q, want %q", got, want)
	}
	if tooLarge.Bytes < 10_000_000 {
		t.Fatalf("total %d bytes, want the whole 10.4 MB", tooLarge.Bytes)
	}
	msg := err.Error()
	for _, want := range []string{"over the 8 MiB sync limit", "http://localhost:43725 (4.2 MiB)", "http://[::1]:43725 (2.3 MiB)", "--domain"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not contain %q", msg, want)
		}
	}

	state, err := p.ReadState([]string{"localhost"})
	if err != nil {
		t.Fatalf("ReadState with --domain localhost: %v", err)
	}
	if len(state.LocalStorage) != 1 || len(state.LocalStorage["http://localhost:43725"]) != 11 {
		t.Fatalf("got %d origins, want localhost's 11 items", len(state.LocalStorage))
	}
}

// One Firefox origin over the limit on its own is listed too.
func TestFirefoxOneOriginOverTheLimit(t *testing.T) {
	p := Profile{Browser: firefoxBrowser(t), Dir: "big", Name: "big", path: t.TempDir()}
	writeFirefoxOrigin(t, p.path, "https://big.example", map[string]string{"a": strings.Repeat("x", MaxStateBytes/2), "b": strings.Repeat("y", MaxStateBytes/2+10)})
	writeFirefoxOrigin(t, p.path, "https://small.example", map[string]string{"k": "v"})

	_, err := p.ReadState(nil)
	var tooLarge *StateTooLargeError
	if !errors.As(err, &tooLarge) || len(tooLarge.Largest) == 0 || tooLarge.Largest[0].Site != "https://big.example" {
		t.Fatalf("ReadState error = %v, want big.example listed first", err)
	}
}

// Chromium storage over the limit lists its largest origins, including those
// read after the limit was passed.
func TestChromiumStateTooLargeListsLargestSites(t *testing.T) {
	p, db := localStorageProfile(t)
	putStorage(t, db, "https://a.example", "k", strings.Repeat("a", 3*1024*1024))
	putStorage(t, db, "https://b.example", "k", strings.Repeat("b", 2*1024*1024))
	putStorage(t, db, "https://c.example", "k", strings.Repeat("c", 4*1024*1024))
	putStorage(t, db, "https://d.example", "k", "small")
	// As a closed browser leaves it: no compaction running during the copy.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	_, err := p.ReadState(nil)
	var tooLarge *StateTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("ReadState error = %v, want a StateTooLargeError", err)
	}
	var sites []string
	for _, s := range tooLarge.Largest {
		sites = append(sites, s.Site)
	}
	if got, want := strings.Join(sites, " "), "https://c.example https://a.example https://b.example https://d.example"; got != want {
		t.Fatalf("largest sites %q, want %q", got, want)
	}
}

func TestStateTooLargeShowsFiveSites(t *testing.T) {
	state := State{LocalStorage: map[string]map[string]string{}, Cookies: []Cookie{{Name: "sid", Value: strings.Repeat("c", 2048), Domain: "x.example"}}}
	for _, site := range []string{"a", "b", "c", "d", "e", "f"} {
		state.LocalStorage["https://"+site+".example"] = map[string]string{"k": strings.Repeat("v", 2*1024*1024)}
	}
	err := newStateTooLarge(state, nil)
	if len(err.Largest) != 5 {
		t.Fatalf("listed %d sites, want 5", len(err.Largest))
	}
	if !strings.HasPrefix(err.Error(), "browser state is 12.0 MiB, over the 8 MiB sync limit; largest: https://a.example (2.0 MiB)") {
		t.Fatalf("message %q", err.Error())
	}
}

// Storage over the limit does not stop the read: cookies are still counted,
// so a large cookie jar shows in the list too.
func TestStateTooLargeStillCountsCookies(t *testing.T) {
	p := Profile{Browser: firefoxBrowser(t), Dir: "large", Name: "large", path: t.TempDir()}
	untarProfile(t, "large-storage.tgz", p.path)
	db, err := sql.Open("sqlite", filepath.Join(p.path, "cookies.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, originAttributes TEXT NOT NULL DEFAULT '',
		name TEXT, value TEXT, host TEXT, path TEXT, expiry INTEGER, isSecure INTEGER, isHttpOnly INTEGER, sameSite INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if _, err := db.Exec(`INSERT INTO moz_cookies (host, name, value, path, expiry, isSecure, isHttpOnly, sameSite)
			VALUES ('example.com', ?, ?, '/', 4102444800000, 1, 1, 1)`, fmt.Sprintf("c%d", i), strings.Repeat("v", 4000)); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	_, err = p.ReadState(nil)
	var tooLarge *StateTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("ReadState error = %v, want a StateTooLargeError", err)
	}
	found := false
	for _, s := range tooLarge.Largest {
		found = found || (s.Site == "cookies" && s.Bytes > 160_000)
	}
	if !found {
		t.Fatalf("cookies missing from %+v", tooLarge.Largest)
	}
}

// Sites measured after the limit count their JSON size: a value of quotes
// takes twice its length once encoded.
func TestStateTooLargeCountsEncodedSize(t *testing.T) {
	p, db := localStorageProfile(t)
	putStorage(t, db, "https://a.example", "k", strings.Repeat("a", 5*1024*1024))
	putStorage(t, db, "https://b.example", "k", strings.Repeat("a", 4*1024*1024))
	putStorage(t, db, "https://c.example", "k", strings.Repeat(`"`, 3*1024*1024))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := p.ReadState(nil)
	var tooLarge *StateTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("ReadState error = %v, want a StateTooLargeError", err)
	}
	if first := tooLarge.Largest[0]; first.Site != "https://c.example" || first.Bytes < 6*1024*1024 {
		t.Fatalf("largest = %+v, want c.example at about 6 MiB encoded", first)
	}
	if tooLarge.Bytes < 15*1024*1024 {
		t.Fatalf("total %d, want at least 15 MiB", tooLarge.Bytes)
	}
}
