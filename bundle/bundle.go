// Package bundle flattens a Python package into the single file the Notte
// functions API accepts.
//
// The API rejects every form of local import: `from . import x` is refused
// outright by the upload validator, and `from .util import x` then fails the
// import allowlist by name — at run time as well, because the Lambda runner
// keeps __import__ bound to safe_import even though it disables the
// RestrictedPython AST policy. So a multi-module function has to become one
// module before it is uploaded, and it has to do so statically: the sys.modules
// prelude every off-the-shelf bundler emits would need imports that are
// themselves blocked.
//
// Flattening is concatenation in dependency order with relative imports
// removed. Names that would collide are an error rather than something to
// mangle, which is what keeps a full Python parser out of this package: nothing
// is ever rewritten, so nothing has to be understood well enough to rewrite.
// It also keeps the artifact readable, which matters because the artifact is
// what the console shows and what tracebacks point at.
//
// This package deliberately does not check imports against the runtime
// allowlist. It used to, by vendoring a copy of the server's lists and a stdlib
// set generated from a pinned CPython — and both drifted within a week of being
// written. `notte stack` requires Python, so the real ScriptValidator runs
// against the artifact instead, and a copy that can disagree with it is worse
// than no copy at all.
package bundle

import (
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// Result is a successful bundle.
type Result struct {
	// Code is the artifact: valid Python defining exactly the names the
	// entrypoint's module would have had.
	Code string
	// Sources are the contributing files in emission order, entrypoint last.
	Sources []string
	// SourceSHA256 covers the set of inputs. It answers "does this need
	// deploying?" and is stable across bundler changes that do not change the
	// sources.
	SourceSHA256 string
	// ArtifactSHA256 covers Code. It answers "what changed upstream?" and is
	// what a remote diff compares against.
	ArtifactSHA256 string
	// Map resolves an artifact line back to the file and line it came from.
	Map *SourceMap
}

// Error is a bundling failure carrying the location that caused it.
type Error struct {
	Path string
	Line int
	Msg  string
	Hint string
	// Err is the underlying failure, such as the fs.FS read error behind a
	// module that could not be loaded. It is nil for errors in the source.
	Err error
}

func (e *Error) Error() string {
	loc := e.Path
	if e.Line > 0 {
		loc = fmt.Sprintf("%s:%d", e.Path, e.Line)
	}
	msg := e.Msg
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	if e.Hint != "" {
		return fmt.Sprintf("%s: %s — %s", loc, msg, e.Hint)
	}
	return fmt.Sprintf("%s: %s", loc, msg)
}

// Unwrap returns the underlying failure, so errors.Is(err, fs.ErrNotExist)
// tells a missing module from an unreadable one.
func (e *Error) Unwrap() error { return e.Err }

func errAt(p string, line int, msg, hint string) *Error {
	return &Error{Path: p, Line: line, Msg: msg, Hint: hint}
}

// Options tunes the emitted artifact.
type Options struct {
	// Header is prepended verbatim. Callers pass provenance here; the bundler
	// does not invent one so that output stays a pure function of the input.
	Header string
}

// module is one parsed source file.
type module struct {
	path    string // slash-separated, relative to the package root
	src     string
	lines   []string
	stmts   []Stmt
	places  []placement // one per stmts entry
	imports []Import
	deps    []string // resolved paths of relative imports, in source order
	// shadowsDir is true when a directory without __init__.py sits beside
	// this module under the same name. Python imports the module, not the
	// directory, which is worth saying when a name is missing from it.
	shadowsDir bool
}

// Bundle flattens the package reachable from entrypoint into one file.
//
// fsys is rooted at the functions directory, and entrypoint is a path within
// it such as "amazon_search/main.py". Only relative imports are followed;
// absolute ones are hoisted and left for the allowlist check.
func Bundle(fsys fs.FS, entrypoint string, opts Options) (*Result, error) {
	mods := map[string]*module{}
	order, err := collect(fsys, entrypoint, mods, nil)
	if err != nil {
		return nil, err
	}
	bound, err := checkCollisions(order, mods)
	if err != nil {
		return nil, err
	}
	if err := checkImportedNames(order, mods, bound); err != nil {
		return nil, err
	}
	return emit(order, mods, opts)
}

// collect loads the entrypoint and everything it reaches, returning modules in
// dependency-first order. stack carries the current resolution path so a cycle
// can be reported as the cycle it is rather than as a stack overflow.
func collect(fsys fs.FS, p string, mods map[string]*module, stack []string) ([]string, error) {
	for i, s := range stack {
		if s == p {
			return nil, errAt(p, 0, "import cycle: "+strings.Join(append(stack[i:], p), " -> "),
				"break the cycle by moving the shared names into their own module")
		}
	}
	if _, done := mods[p]; done {
		return nil, nil
	}

	m, err := load(fsys, p)
	if err != nil {
		return nil, err
	}
	mods[p] = m

	var order []string
	for _, dep := range m.deps {
		sub, err := collect(fsys, dep, mods, append(stack, p))
		if err != nil {
			return nil, err
		}
		order = append(order, sub...)
	}
	return append(order, p), nil
}

func load(fsys fs.FS, p string) (*module, error) {
	raw, err := fs.ReadFile(fsys, p)
	if err != nil {
		// A relative import naming a package rather than a module lands here,
		// because the flattener resolves every target to a single .py file.
		// `from .pkg import sub` where sub is pkg/sub.py has no single file to
		// inline, so it is refused rather than emitted as a binding that does
		// not exist.
		e := errAt(p, 0, "cannot read module", "")
		if dir := strings.TrimSuffix(p, ".py"); dirExists(fsys, dir) {
			e = errAt(p, 0, "cannot inline a package",
				fmt.Sprintf("%s is a directory; import the module directly, e.g. from .%s.<module> import <name>",
					dir, path.Base(dir)))
		}
		e.Err = err
		return nil, e
	}
	src := string(raw)
	m := &module{
		path:       p,
		src:        src,
		lines:      strings.Split(src, "\n"),
		stmts:      Scan(src),
		shadowsDir: dirExists(fsys, strings.TrimSuffix(p, ".py")),
	}
	m.places = place(m.stmts)

	for i, s := range m.stmts {
		// A relative import inside a block would have to be rewritten in
		// place, and rewriting is the thing this design avoids. That covers a
		// one-line body after `def run():` as much as an indented one.
		// Absolute ones are harmless where they are.
		if h, ok := splitHeader(s.Text); ok && h.body != "" {
			if im, ok := ParseImport(Stmt{Text: h.body}); ok && im.Kind == ImportRelative {
				return nil, errNestedRelative(p, s)
			}
		}
		im, ok := ParseImport(s)
		if !ok {
			continue
		}
		if m.places[i].nested {
			if im.Kind == ImportRelative {
				return nil, errNestedRelative(p, s)
			}
			continue
		}
		// Emission drops or rewrites whole lines, so an import sharing a line
		// with anything else would take its neighbour with it. Rejecting is
		// cheap for the author to fix and PEP 8 asks for it anyway; a sub-line
		// rewriter is a lot of machinery for `import os; x = 1`.
		if sharesLine(m.stmts, s) {
			return nil, errAt(p, s.StartLine, "import shares a line with another statement",
				"put each import on its own line")
		}
		m.imports = append(m.imports, im)

		switch im.Kind {
		case ImportFuture:
			if len(im.Names) != 1 || im.Names[0].Name != "annotations" {
				return nil, errAt(p, s.StartLine, "only 'from __future__ import annotations' is allowed", "")
			}
			if im.Names[0].Alias != "" {
				// The bundle keeps one plain future import at its top, so the
				// alias would be dropped and its name left unbound.
				return nil, errAt(p, s.StartLine, "an alias on a __future__ import cannot be kept by the bundle",
					"drop the alias: from __future__ import annotations")
			}
		case ImportRelative:
			if im.Star {
				return nil, errAt(p, s.StartLine, "star imports cannot be flattened",
					"import the names explicitly")
			}
			if im.Module == "" {
				return nil, errAt(p, s.StartLine, "'from . import <module>' cannot be flattened",
					fmt.Sprintf("use 'from .%s import <name>' instead", firstName(im)))
			}
			dep, err := resolve(p, im)
			if err != nil {
				return nil, err
			}
			// Python's finder tries a regular package before a module of
			// the same name, so with pkg/__init__.py present `.pkg` is the
			// package even when pkg.py exists. A directory without
			// __init__.py is a namespace package, which loses to pkg.py.
			if dir := strings.TrimSuffix(dep, ".py"); fileExists(fsys, dir+"/__init__.py") {
				return nil, errAt(p, s.StartLine, "cannot inline a package",
					fmt.Sprintf("%s/__init__.py makes %s a package, which Python imports instead of %s; import the module directly, e.g. from .%s.<module> import <name>",
						dir, dir, dep, path.Base(dir)))
			}
			m.deps = append(m.deps, dep)
		}
	}
	return m, nil
}

func errNestedRelative(p string, s Stmt) *Error {
	return errAt(p, s.StartLine, "relative import inside an indented block",
		"move it to the top of the file")
}

// sharesLine reports whether any other statement begins inside this one's span.
func sharesLine(stmts []Stmt, target Stmt) bool {
	for _, other := range stmts {
		if other == target {
			continue
		}
		if other.StartLine >= target.StartLine && other.StartLine <= target.EndLine {
			return true
		}
	}
	return false
}

// dirExists reports whether a package directory sits where a module was
// expected, which is the difference between a typo and an unsupported import.
func dirExists(fsys fs.FS, dir string) bool {
	info, err := fs.Stat(fsys, dir)
	return err == nil && info.IsDir()
}

// fileExists reports whether a regular file is at p.
func fileExists(fsys fs.FS, p string) bool {
	info, err := fs.Stat(fsys, p)
	return err == nil && !info.IsDir()
}

func firstName(im Import) string {
	if len(im.Names) > 0 {
		return im.Names[0].Name
	}
	return "mod"
}

// resolve turns a relative import into a path within the package root.
//
// Level 1 is the importing module's own package, level 2 its parent, and so
// on — the same rule Python uses, so a layout that resolves here resolves in
// the editor too.
func resolve(from string, im Import) (string, error) {
	pkg := path.Dir(from)
	if pkg == "." {
		pkg = ""
	}
	for i := 1; i < im.Level; i++ {
		if pkg == "" {
			return "", errAt(from, im.Stmt.StartLine,
				"relative import goes above the functions directory", "")
		}
		pkg = path.Dir(pkg)
		if pkg == "." {
			pkg = ""
		}
	}
	rel := strings.ReplaceAll(im.Module, ".", "/") + ".py"
	if pkg == "" {
		return rel, nil
	}
	return pkg + "/" + rel, nil
}

// checkCollisions rejects two modules defining the same module-level name.
//
// Concatenation makes the later definition win silently, so this is reported
// rather than resolved. Aliases count: `from .parse import clean as fetch`
// introduces `fetch` exactly as a def would. So do names bound inside
// module-level if/try/with/for/while blocks, which run in the module namespace
// as much as column-zero statements do; def and class bodies are their own
// namespaces and are skipped, except for names they declare global, which
// they bind in the module namespace.
//
// With more than one module, an absolute star import is refused: it binds
// names that cannot be known without importing the module.
//
// It returns, per module, the names its module scope binds when it runs, for
// checkImportedNames. Those include unaliased relative imports, which are not
// collisions but do bind the name in the module that makes them.
func checkCollisions(order []string, mods map[string]*module) (map[string]map[string]bool, error) {
	seen := map[string]owner{}
	flagTouched := touchesTypeChecking(order, mods)
	bound := map[string]map[string]bool{}

	for _, p := range order {
		m := mods[p]
		bound[p] = map[string]bool{}
		// What this module bound so far, in source order. Hoisting moves a
		// column-zero import above everything else, so an import rebinding a
		// name bound earlier in the same module would run first and lose.
		local := map[string]owner{}
		// Guards (see placement.guard) whose condition is typing's own
		// TYPE_CHECKING, so their suite never runs.
		inert := map[int]bool{}
		// Guards whose condition names typing's TYPE_CHECKING, whether or not
		// some code might set it. Their bindings do not count as bound for
		// checkImportedNames: refusing an import is the safe side there.
		typingGuard := map[int]bool{}
		for i, s := range m.stmts {
			pl := m.places[i]
			h, isHeader := splitHeader(s.Text)
			var bindings []binding
			if pl.module {
				if isHeader && h.match && len(order) > 1 {
					// Patterns bind names (`case VALUE:` assigns VALUE) in
					// forms this package does not read, so a collision could
					// go unseen.
					return nil, errAt(p, s.StartLine, "a module-level match statement cannot be checked for name collisions",
						"move it into a function")
				}
				if im, ok := starImport(s, h, isHeader); ok && len(order) > 1 {
					return nil, errAt(p, s.StartLine,
						fmt.Sprintf("'from %s import *' binds names that cannot be checked for collisions with the other bundled modules", im.Module),
						fmt.Sprintf("import the names explicitly: from %s import <name>, ...", im.Module))
				}
				if pl.opensGuard {
					typingGuard[i+1] = isTypingFlag(typeCheckingFlag(h), local)
					inert[i+1] = !flagTouched && typingGuard[i+1]
				}
				bindings = moduleBindings(s, h, isHeader)
			}
			for _, n := range declaredGlobals(s, h, isHeader, pl) {
				bindings = append(bindings, binding{name: n})
			}
			hoisted := false
			if pl.module && !pl.nested {
				if im, ok := ParseImport(s); ok && (im.Kind == ImportAbsolute || im.Kind == ImportFrom) {
					hoisted = true
				}
			}
			// A binding that never runs cannot be overtaken by a hoisted
			// import, so it stays out of local. It still counts across
			// modules below: a runtime lookup of annotations
			// (typing.get_type_hints, pydantic) would find another module's
			// definition under the name.
			neverRuns := inert[pl.guard] || (pl.opensGuard && inert[i+1])
			if typedOut := typingGuard[pl.guard] || (pl.opensGuard && typingGuard[i+1]); !typedOut {
				for _, b := range bindings {
					bound[p][b.name] = true
				}
				// Relative imports are only ever at module level: load refuses
				// one in a block. A __future__ import does not count: it is
				// hoisted to the top of the bundle, where another module's
				// definition of the name would win (checkImportedNames).
				if im, ok := ParseImport(s); ok && im.Kind == ImportRelative && pl.module {
					for _, n := range im.Bindings() {
						bound[p][n] = true
					}
				}
			}
			for _, b := range bindings {
				if before, ok := local[b.name]; ok && hoisted && (b.ident == "" || before.ident != b.ident) {
					return nil, errAt(p, s.StartLine,
						fmt.Sprintf("this import rebinds %q, which line %d already bound; imports are moved to the top of the bundle, so it would run first and line %d would win",
							b.name, before.line, before.line),
						"import it under another name, or move it above line "+fmt.Sprint(before.line))
				}
				before, ok := local[b.name]
				switch {
				case neverRuns:
					// Left out of local, see above.
				case ok && before.ident != b.ident:
					// Bound to different things in this module: no later
					// import may be hoisted over that, even an identical one,
					// so the name stays marked from its first conflict on.
					local[b.name] = owner{path: p, line: before.line}
				case !ok:
					local[b.name] = owner{path: p, line: s.StartLine, ident: b.ident}
				}
				prev, dup := seen[b.name]
				if dup && prev.path != p && (b.ident == "" || b.ident != prev.ident) {
					if b.ident != "" && prev.ident != "" {
						return nil, errAt(p, s.StartLine,
							fmt.Sprintf("%s:%d binds %q to %s and %s:%d binds it to %s",
								prev.path, prev.line, b.name, prev.ident, p, s.StartLine, b.ident),
							"import the same thing in both or rename one of them")
					}
					return nil, errAt(p, s.StartLine,
						fmt.Sprintf("%s:%d and %s:%d both define %q", prev.path, prev.line, p, s.StartLine, b.name),
						"rename one of them")
				}
				if dup && prev.path != p {
					// The same import as another module's: that module keeps
					// the name, so a later rebind here is checked against it.
					continue
				}
				if dup && prev.ident != b.ident {
					// Rebinding within a module: the name no longer reliably
					// holds the import, so treat it as defined here.
					b.ident = ""
				}
				seen[b.name] = owner{path: p, line: s.StartLine, ident: b.ident}
			}
		}
	}
	return bound, nil
}

// checkImportedNames requires every name a relative import asks for to be
// bound at the target module's scope. Python raises ImportError at the import
// when it is not; flattened, the import is gone and the name is a NameError
// wherever it is first used, or silently another module's if one defines it.
//
// bound over-approximates, as checkCollisions does: a name bound in any
// module-level block, or declared global in a function, counts whether or not
// that code runs. Names the bundler cannot see at all are never assumed
// present. Targets come before their importers in order, so a target with an
// absolute star import or a module-level match has already been refused by
// checkCollisions; anything else that binds unseen (globals()[...], a module
// __getattr__) leaves the name missing here, and the import is refused.
func checkImportedNames(order []string, mods map[string]*module, bound map[string]map[string]bool) error {
	for _, p := range order {
		m := mods[p]
		deps := m.deps
		for _, im := range m.imports {
			if im.Kind != ImportRelative {
				continue
			}
			// load appends one dep per relative import, in the same order.
			dep := deps[0]
			deps = deps[1:]
			for _, n := range im.Names {
				if bound[dep][n.Name] {
					continue
				}
				if isFutureName(mods[dep], n.Name) {
					return errAt(p, im.Stmt.StartLine,
						fmt.Sprintf("%q in %s is a __future__ feature, not a value the module defines", n.Name, dep),
						"write 'from __future__ import annotations' in this file instead")
				}
				hint := fmt.Sprintf("define %s at the top level of %s, or import it from the module that does", n.Name, dep)
				if mods[dep].shadowsDir {
					dir := strings.TrimSuffix(dep, ".py")
					hint = fmt.Sprintf("Python imports %s, not the %s directory beside it, which has no __init__.py; rename one of them",
						dep, dir)
				}
				return errAt(p, im.Stmt.StartLine, fmt.Sprintf("%q is not defined at the top level of %s", n.Name, dep), hint)
			}
		}
	}
	return nil
}

// isFutureName reports whether name is bound in m by its
// `from __future__ import annotations`: a compiler feature the bundle hoists to
// its top, not a value of the module.
func isFutureName(m *module, name string) bool {
	for _, im := range m.imports {
		if im.Kind != ImportFuture {
			continue
		}
		for _, n := range im.Bindings() {
			if n == name {
				return true
			}
		}
	}
	return false
}

// starImport is the absolute `from x import *` a module-scope statement
// makes, either itself or as the one-line body of a compound statement. A star
// import in a def body is a SyntaxError, so a def's body is not searched.
func starImport(s Stmt, h header, isHeader bool) (Import, bool) {
	text := s.Text
	if isHeader {
		if h.scope {
			return Import{}, false
		}
		text = h.body
	}
	im, ok := ParseImport(Stmt{Text: text})
	return im, ok && im.Kind == ImportFrom && im.Star
}

// declaredGlobals are the names a `global` statement inside a def or class
// body declares. Every assignment to such a name in that body binds it in the
// module namespace, so it is a module binding of the module the body is in.
// The declaration alone is counted, whether or not anything is assigned: that
// can only over-report. At module level `global` changes nothing.
func declaredGlobals(s Stmt, h header, isHeader bool, pl placement) []string {
	var out []string
	if !pl.module {
		out = append(out, globalNames(s.Text)...)
	}
	if isHeader && h.body != "" && (h.scope || !pl.module) {
		out = append(out, globalNames(h.body)...)
	}
	return out
}

func globalNames(text string) []string {
	rest, ok := cutKeyword(text, "global")
	if !ok {
		return nil
	}
	var out []string
	for _, part := range strings.Split(rest, ",") {
		if n := strings.TrimSpace(part); isIdentifier(n) {
			out = append(out, n)
		}
	}
	return out
}

// isTypingFlag reports whether cond, as typeCheckingFlag returns it, names
// typing's TYPE_CHECKING given what this module has bound so far. A module may
// define its own TYPE_CHECKING, or rebind it, and then the block can run.
// Another module binding the name differently is a collision and is refused
// on its own.
func isTypingFlag(cond string, local map[string]owner) bool {
	switch cond {
	case "TYPE_CHECKING":
		id := local["TYPE_CHECKING"].ident
		return id == "typing.TYPE_CHECKING" || id == "typing_extensions.TYPE_CHECKING"
	case "typing.TYPE_CHECKING":
		return local["typing"].ident == "typing"
	}
	return false
}

// touchesTypeChecking reports whether any bundled module mentions
// TYPE_CHECKING other than in an import or as the exact condition of an `if`,
// or has a star import. Such code may set typing's flag
// (`typing.TYPE_CHECKING = True`, or setattr with the name in a string), or
// rebind TYPE_CHECKING or typing unseen, and then a guarded block runs. Any
// other mention is treated the same way: it only costs the hoisting exemption.
func touchesTypeChecking(order []string, mods map[string]*module) bool {
	for _, p := range order {
		for _, s := range mods[p].stmts {
			text := s.Text
			if h, ok := splitHeader(text); ok {
				if im, ok := ParseImport(Stmt{Text: h.body}); ok && im.Star {
					return true
				}
				if typeCheckingFlag(h) != "" {
					text = h.body
				}
			}
			im, isImport := ParseImport(Stmt{Text: text})
			if isImport && im.Star {
				return true
			}
			if !isImport && strings.Contains(text, "TYPE_CHECKING") {
				return true
			}
		}
	}
	return false
}

// owner is where a name was bound, and to what.
type owner struct {
	path  string
	line  int
	ident string // see binding.ident
}

// binding is a module-level name and, for an absolute import, what it is bound
// to.
type binding struct {
	name string
	// ident is the dotted path an absolute import binds the name to, such as
	// "json" for `import json` or "os.path" for both `import os.path as path`
	// and `from os import path`. Two modules binding a name to the same ident
	// share one object, so that is not a collision. It is "" for every other
	// binding, which is always its module's own.
	ident string
}

// moduleBindings are the names a module-scope statement binds. A compound
// header with its body on the same line binds through both, except that the
// body of a one-line def or class is its own namespace.
func moduleBindings(s Stmt, h header, isHeader bool) []binding {
	if !isHeader {
		return bindingsOwnedBy(s.Text)
	}
	out := bindingsOwnedBy(h.text)
	if h.body != "" && !h.scope {
		out = append(out, bindingsOwnedBy(h.body)...)
	}
	return out
}

// bindingsOwnedBy are the names a statement introduces into the flattened
// namespace.
//
// An unaliased relative import is excluded: `from .parse import clean` refers
// to the very definition that will be concatenated in, so counting it would
// report every shared helper as colliding with itself. Absolute imports carry
// what they bind, so identical imports in several modules (which hoisting
// deduplicates) are allowed and different ones under the same name are not.
func bindingsOwnedBy(text string) []binding {
	s := Stmt{Text: text}
	im, isImport := ParseImport(s)
	if !isImport {
		var out []binding
		for _, n := range TopLevelBindings(s) {
			out = append(out, binding{name: n})
		}
		return out
	}
	var out []binding
	switch im.Kind {
	case ImportRelative:
		for _, n := range im.Names {
			if n.Alias != "" {
				out = append(out, binding{name: n.Alias})
			}
		}
	case ImportAbsolute:
		for _, n := range im.Names {
			ident := n.Name
			if n.Alias == "" {
				ident = n.Binding() // `import a.b` binds a
			}
			out = append(out, binding{name: n.Binding(), ident: ident})
		}
	case ImportFrom:
		for _, n := range im.Names {
			out = append(out, binding{name: n.Binding(), ident: im.Module + "." + n.Name})
		}
	}
	return out
}
