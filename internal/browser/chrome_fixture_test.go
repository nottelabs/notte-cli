package browser

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// extractChromeFixture unpacks a LevelDB folder that real Chrome wrote
// (testdata/chrome, see gen-local-storage.mjs) into dir.
func extractChromeFixture(t *testing.T, archive, dir string) {
	t.Helper()
	file, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(gz)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		out, err := os.OpenFile(filepath.Join(dir, filepath.Base(header.Name)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, reader); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A profile Chrome 158 wrote over three runs, with table compactions while
// later writes were still only in its reused log: the shape of a profile in
// daily use, which synthetic goleveldb fixtures never reach.
func TestChromeWrittenLocalStorageWithReusedLog(t *testing.T) {
	p := Profile{Dir: "Default", Name: "Fixture", path: t.TempDir()}
	extractChromeFixture(t, filepath.Join("testdata", "chrome", "local-storage-reused-log.tgz"),
		filepath.Join(p.path, "Local Storage", "leveldb"))
	state, err := p.ReadState([]string{"app.test"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"phase":            "3",
		"written-in-run-1": "value-1",
		"written-in-run-2": "value-2",
		"written-in-run-3": "value-3",
		"unicode":          "café ✓ 3",
	}
	got := state.LocalStorage["http://app.test:8765"]
	if len(state.LocalStorage) != 1 || len(got) != len(want) {
		t.Fatalf("unexpected origins or keys: %d origins, %d keys", len(state.LocalStorage), len(got))
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("%s = %q, want %q", key, got[key], value)
		}
	}
}
