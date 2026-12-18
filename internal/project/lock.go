package project

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// LockVersion is the schema version of notte.lock.json.
const LockVersion = 1

// Lock maps functions in the tree to the function they became, per environment.
//
// Path is the identity and ids live per environment, which is what lets one
// tree serve dev, staging and prod. marketplace established both halves: an id
// in a filename ties the tree to one environment, and a tree-wide content hash
// means pushing to prod silently marks dev up to date.
type Lock struct {
	Version   int         `json:"version"`
	Functions []LockEntry `json:"functions"`
	// Connectors are keyed by catalog slug rather than path. A connector has
	// no function id to carry: the API owns its two functions, and the slug is
	// the identity an import addresses.
	Connectors []ConnectorLockEntry `json:"connectors,omitempty"`
}

// ConnectorLockEntry is one connector's per-environment state.
type ConnectorLockEntry struct {
	Slug string                    `json:"slug"`
	Envs map[string]ConnectorState `json:"envs"`
}

// ConnectorState is what one environment holds of one connector, as of the
// last deploy from this checkout.
type ConnectorState struct {
	// Revision is the catalog revision that deploy installed or found. The
	// next one is derived from it, so nobody maintains it by hand.
	Revision int `json:"revision"`
	// ContentSHA256 is the bundle digest with the revision left out. It
	// answers "does this need deploying?" offline: the revision is chosen at
	// deploy time, so it cannot be part of what is compared beforehand.
	ContentSHA256 string `json:"content_sha256"`
	// BundleSHA256 is the digest of the bundle as imported, revision
	// included: the value the API echoed back.
	BundleSHA256 string `json:"bundle_sha256"`
}

// ConnectorState returns what env knows about the connector slug.
func (l *Lock) ConnectorState(slug, env string) (ConnectorState, bool) {
	for _, e := range l.Connectors {
		if e.Slug == slug {
			st, ok := e.Envs[env]
			return st, ok
		}
	}
	return ConnectorState{}, false
}

// RecordConnector stores what env now holds of slug.
func (l *Lock) RecordConnector(slug, env string, state ConnectorState) {
	for i := range l.Connectors {
		if l.Connectors[i].Slug == slug {
			if l.Connectors[i].Envs == nil {
				l.Connectors[i].Envs = map[string]ConnectorState{}
			}
			l.Connectors[i].Envs[env] = state
			return
		}
	}
	l.Connectors = append(l.Connectors, ConnectorLockEntry{Slug: slug, Envs: map[string]ConnectorState{env: state}})
}

// LockEntry is one function's per-environment state.
type LockEntry struct {
	// Path is the entrypoint relative to the functions directory.
	Path string `json:"path"`
	// Envs is keyed by environment name.
	Envs map[string]EnvState `json:"envs"`
}

// EnvState is what one environment knows about one function.
type EnvState struct {
	FunctionID string `json:"function_id"`
	// Version is the server-assigned version last seen, e.g. v20260821_162138.
	Version  string   `json:"version,omitempty"`
	Versions []string `json:"versions,omitempty"`

	// SourceSHA256 covers the set of contributing source files and answers
	// "does this need deploying?".
	SourceSHA256 string `json:"source_sha256"`
	// ArtifactSHA256 covers the bundled bytes and answers "what changed
	// upstream?". Two hashes rather than one because bundling is lossy: the
	// artifact cannot be turned back into the sources that produced it.
	ArtifactSHA256 string `json:"artifact_sha256"`

	// Project is the function project deploy last put the function in, from
	// its folder's project.toml. Empty when deploy never set one, which is not
	// the same as "in no project": a function adopted by pull, or deployed
	// from outside any project folder, may be in a project the console chose,
	// and deploy leaves that alone. Only a project deploy set is one it takes
	// back when the function leaves its project folder.
	Project string `json:"project,omitempty"`
}

// LoadLock reads notte.lock.json. A missing lock is an empty one, not an
// error: that is a project that has never deployed.
func LoadLock(dir string) (*Lock, error) {
	raw, err := os.ReadFile(filepath.Join(dir, LockName))
	if os.IsNotExist(err) {
		return &Lock{Version: LockVersion}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", LockName, err)
	}

	var lock Lock
	if err := json.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("%s: %w", LockName, err)
	}
	if lock.Version > LockVersion {
		return nil, fmt.Errorf("%s was written by a newer notte (schema v%d, this build understands v%d)",
			LockName, lock.Version, LockVersion)
	}
	lock.Version = LockVersion
	return &lock, nil
}

// Save writes the lock, sorted, one function per line.
//
// The formatting is deliberate. marketplace carries 2,049 entries and stays
// reviewable in a diff only because each is a single line, so a change shows
// as one changed line rather than a reflowed block.
func (l *Lock) Save(dir string) error {
	sort.Slice(l.Functions, func(i, j int) bool { return l.Functions[i].Path < l.Functions[j].Path })
	sort.Slice(l.Connectors, func(i, j int) bool { return l.Connectors[i].Slug < l.Connectors[j].Slug })

	var buf bytes.Buffer
	buf.WriteString("{\n")
	fmt.Fprintf(&buf, "  \"version\": %d,\n", l.Version)
	if err := writeLines(&buf, "functions", l.Functions, len(l.Connectors) > 0); err != nil {
		return err
	}
	// Only when there are any, so a stack of functions keeps the exact lock
	// it had before connectors existed.
	if len(l.Connectors) > 0 {
		if err := writeLines(&buf, "connectors", l.Connectors, false); err != nil {
			return err
		}
	}
	buf.WriteString("}\n")

	return os.WriteFile(filepath.Join(dir, LockName), buf.Bytes(), 0o644)
}

// writeLines writes a JSON array member with one element per line.
func writeLines[T any](buf *bytes.Buffer, key string, entries []T, more bool) error {
	fmt.Fprintf(buf, "  %q: [\n", key)
	for i, entry := range entries {
		line, err := json.Marshal(entry)
		if err != nil {
			return fmt.Errorf("encode %s: %w", key, err)
		}
		buf.WriteString("    ")
		buf.Write(line)
		if i < len(entries)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString("  ]")
	if more {
		buf.WriteByte(',')
	}
	buf.WriteByte('\n')
	return nil
}

// Entry returns the entry for a path, or nil.
func (l *Lock) Entry(path string) *LockEntry {
	for i := range l.Functions {
		if l.Functions[i].Path == path {
			return &l.Functions[i]
		}
	}
	return nil
}

// State returns what env knows about path.
func (l *Lock) State(path, env string) (EnvState, bool) {
	entry := l.Entry(path)
	if entry == nil {
		return EnvState{}, false
	}
	st, ok := entry.Envs[env]
	return st, ok
}

// Record stores the outcome of a write to env.
//
// The content hashes always advance to what was pushed, even when the caller
// could not read the version back. marketplace learned this the hard way:
// tying the hash to a successful read-back meant a transient error on the
// confirmation request minted a duplicate upstream version on the next run.
// Stale version strings are recoverable; a re-push is not.
func (l *Lock) Record(path, env string, state EnvState) {
	entry := l.Entry(path)
	if entry == nil {
		l.Functions = append(l.Functions, LockEntry{Path: path, Envs: map[string]EnvState{}})
		entry = &l.Functions[len(l.Functions)-1]
	}
	if entry.Envs == nil {
		entry.Envs = map[string]EnvState{}
	}
	prev := entry.Envs[env]
	if state.Version == "" {
		state.Version = prev.Version
	}
	if state.Versions == nil {
		state.Versions = prev.Versions
	}
	entry.Envs[env] = state
}

// Forget drops what env knows about path, and the entry once no environment
// knows it. A function moved to another folder is recorded under its new path,
// and its old one must stop claiming the same function id.
func (l *Lock) Forget(path, env string) {
	for i := range l.Functions {
		if l.Functions[i].Path != path {
			continue
		}
		delete(l.Functions[i].Envs, env)
		if len(l.Functions[i].Envs) == 0 {
			l.Functions = append(l.Functions[:i], l.Functions[i+1:]...)
		}
		return
	}
}

// Prune drops entries whose path is no longer in the tree.
//
// Only safe to call after a complete walk. A partial run — a --limit, or a
// failed download — must never reach this, or absence gets read as deletion.
func (l *Lock) Prune(known map[string]bool) []string {
	var dropped []string
	kept := l.Functions[:0]
	for _, entry := range l.Functions {
		if known[entry.Path] {
			kept = append(kept, entry)
			continue
		}
		dropped = append(dropped, entry.Path)
	}
	l.Functions = kept
	sort.Strings(dropped)
	return dropped
}
