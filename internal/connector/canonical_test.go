package connector

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// normalize turns decoded JSON into the types a bundle holds: integers rather
// than json.Number.
func normalize(t *testing.T, v any) any {
	t.Helper()
	switch x := v.(type) {
	case json.Number:
		n, err := x.Int64()
		if err != nil {
			t.Fatalf("fixture number %s is not an integer", x)
		}
		return int(n)
	case []any:
		for i := range x {
			x[i] = normalize(t, x[i])
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = normalize(t, x[k])
		}
		return x
	}
	return v
}

// The fixture is Python's own output (testdata/canonical_cases.py), from the
// exact json.dumps call the API hashes a bundle with. Agreeing with it byte
// for byte is the whole requirement: one differing byte, and every import is
// refused as a corrupt bundle.
func TestCanonicalMatchesPythonByteForByte(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "canonical_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var cases []struct {
		Name      string `json:"name"`
		Payload   any    `json:"payload"`
		Canonical string `json:"canonical"`
		SHA256    string `json:"sha256"`
	}
	if err := dec.Decode(&cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases in the fixture")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			got, err := Canonical(normalize(t, c.Payload))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.Canonical {
				t.Fatalf("canonical differs from Python's\n got: %q\nwant: %q", got, c.Canonical)
			}
			digest, err := CanonicalSHA256(normalize(t, c.Payload))
			if err != nil {
				t.Fatal(err)
			}
			if digest != c.SHA256 {
				t.Fatalf("sha256 = %s, want %s", digest, c.SHA256)
			}
		})
	}
}

func TestCanonicalRejectsTypesABundleNeverHolds(t *testing.T) {
	if _, err := Canonical(map[string]any{"f": 1.5}); err == nil {
		t.Fatal("a float should be refused rather than encoded in a way Python might not match")
	}
}

func testBundle() Bundle {
	return Bundle{
		Revision: 3,
		Template: map[string]any{"slug": "bluesky", "name": "Bluesky", "login_url": nil, "allowed_domains": []any{}},
		Login:    Role{Name: "Bluesky managed login", Source: "def run(session_id: str):\n    return 1\n"},
		Verifier: Role{Name: "Bluesky login verifier", Source: "def run(session_id: str):\n    return 2\n"},
	}
}

// The body carries its own digest, computed over everything but itself, and
// each role's source digest. The API recomputes all three.
func TestBodyCarriesTheDigestsTheAPIRecomputes(t *testing.T) {
	b := testBundle()
	body, digest, err := b.Body()
	if err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&sent); err != nil {
		t.Fatal(err)
	}
	if sent["bundle_sha256"] != digest {
		t.Fatalf("body digest %v, returned %s", sent["bundle_sha256"], digest)
	}
	delete(sent, "bundle_sha256")
	recomputed, err := CanonicalSHA256(normalize(t, sent))
	if err != nil {
		t.Fatal(err)
	}
	if recomputed != digest {
		t.Fatalf("the API would recompute %s, not %s", recomputed, digest)
	}
	login := sent["login_function"].(map[string]any)
	if login["sha256"] != SourceSHA256(b.Login.Source) {
		t.Fatal("the login digest must be over its source")
	}
}

// The content digest ignores the revision, so status can compare before a
// revision is chosen, and role copy, which the API only writes with new code;
// the bundle digest covers both.
func TestContentDigestIgnoresTheRevision(t *testing.T) {
	a, b := testBundle(), testBundle()
	b.Revision = 9
	ca, _ := a.ContentSHA256()
	cb, _ := b.ContentSHA256()
	if ca != cb {
		t.Fatal("the revision must not change the content digest")
	}
	da, _ := a.SHA256()
	db, _ := b.SHA256()
	if da == db {
		t.Fatal("the revision must change the bundle digest")
	}
	b.Verifier.Description = "changed"
	if cb2, _ := b.ContentSHA256(); cb2 != ca {
		t.Fatal("role copy alone is never written by an import, so it is not content")
	}
	b.Verifier.Source += "# edit\n"
	if cb3, _ := b.ContentSHA256(); cb3 == ca {
		t.Fatal("a role's source is content")
	}
	b = testBundle()
	b.Template["name"] = "Renamed"
	if cb4, _ := b.ContentSHA256(); cb4 == ca {
		t.Fatal("the template is content")
	}
}

func TestBodyRefusesWhatTheAPIWouldRefuse(t *testing.T) {
	b := testBundle()
	b.Login.Source = "x = '\xff'\n"
	if _, _, err := b.Body(); err == nil {
		t.Fatal("a source that is not UTF-8 cannot hash the same on both sides")
	}
	b = testBundle()
	b.Revision = 0
	if _, _, err := b.Body(); err == nil {
		t.Fatal("the API takes revisions from 1")
	}
}
