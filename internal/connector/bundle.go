package connector

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"unicode/utf8"
)

// SchemaVersion is the bundle format ManagedAuthTemplateBundle accepts.
const SchemaVersion = 1

// Role is one of a connector's two functions as the bundle carries it.
type Role struct {
	Name        string
	Description string
	// Source is the bundled artifact: the one file that runs.
	Source string
}

// Bundle is the import payload: a template and both roles, which the API
// installs together in one transaction.
type Bundle struct {
	Revision int
	Template map[string]any
	Login    Role
	Verifier Role
}

// SourceSHA256 is the digest the API checks a role's source against.
func SourceSHA256(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}

func (r Role) payload() map[string]any {
	return map[string]any{
		"name":        r.Name,
		"description": r.Description,
		"source":      r.Source,
		"sha256":      SourceSHA256(r.Source),
	}
}

func (b Bundle) payload() map[string]any {
	return map[string]any{
		"schema_version":    SchemaVersion,
		"revision":          b.Revision,
		"template":          b.Template,
		"login_function":    b.Login.payload(),
		"verifier_function": b.Verifier.payload(),
	}
}

// Check refuses a bundle the API could not hash the way this package does.
// A source is text the API decodes as UTF-8; bytes that are not would make
// the two digests disagree, reported as a corrupt bundle.
func (b Bundle) Check() error {
	for _, r := range []struct {
		role string
		src  string
	}{{"login", b.Login.Source}, {"verifier", b.Verifier.Source}} {
		if !utf8.ValidString(r.src) {
			return fmt.Errorf("the %s source is not valid UTF-8", r.role)
		}
	}
	if b.Revision < 1 {
		return fmt.Errorf("revision %d: the API takes revisions from 1", b.Revision)
	}
	return nil
}

// SHA256 is bundle_sha256: the canonical digest of everything but itself.
func (b Bundle) SHA256() (string, error) {
	return CanonicalSHA256(b.payload())
}

// ContentSHA256 is what an import can change: the template and each role's
// source. It leaves out the revision, which is chosen at deploy time, and each
// role's name and description, which the API only writes with a new version
// of that role's code. A copy-only edit is therefore not reported as deployed
// when the environment still shows the old copy.
func (b Bundle) ContentSHA256() (string, error) {
	return CanonicalSHA256(map[string]any{
		"schema_version":    SchemaVersion,
		"template":          b.Template,
		"login_function":    map[string]any{"sha256": SourceSHA256(b.Login.Source)},
		"verifier_function": map[string]any{"sha256": SourceSHA256(b.Verifier.Source)},
	})
}

// Body is the request body: the payload with its digest.
func (b Bundle) Body() ([]byte, string, error) {
	if err := b.Check(); err != nil {
		return nil, "", err
	}
	digest, err := b.SHA256()
	if err != nil {
		return nil, "", err
	}
	p := b.payload()
	p["bundle_sha256"] = digest
	raw, err := Canonical(p)
	return raw, digest, err
}
