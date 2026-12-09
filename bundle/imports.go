package bundle

import (
	"sort"
	"strings"
)

// ImportKind classifies a top-level import statement. The distinction that
// matters is Relative versus everything else: relative imports are resolved
// and inlined, absolute ones are hoisted verbatim and checked against the
// runtime allowlist.
type ImportKind int

const (
	NotImport ImportKind = iota
	ImportAbsolute
	ImportFrom
	ImportRelative
	ImportFuture
)

// Name is one imported name, with the alias it was bound under if any.
type Name struct {
	Name  string
	Alias string
}

// Binding is the module-level name this import actually defines.
//
// `import a.b` binds a, not a.b — the submodule is reached through the parent.
// Aliasing changes that to the alias in every form.
func (n Name) Binding() string {
	if n.Alias != "" {
		return n.Alias
	}
	if i := strings.IndexByte(n.Name, '.'); i >= 0 {
		return n.Name[:i]
	}
	return n.Name
}

// Import is a parsed top-level import statement.
type Import struct {
	Kind   ImportKind
	Level  int    // leading dots; relative imports only
	Module string // "" for `import x` and for `from . import x`
	Names  []Name
	Star   bool
	Stmt   Stmt
}

// Bindings are the module-level names this statement introduces.
func (im Import) Bindings() []string {
	out := make([]string, 0, len(im.Names))
	for _, n := range im.Names {
		out = append(out, n.Binding())
	}
	return out
}

// ParseImport reads an import statement, or reports false if the statement is
// not one. Input is Stmt.Text, so continuations are already joined.
//
// It reads tokens the way Python does: space, tab and form feed all separate
// them, and none is needed next to a dot, a bracket or a star, so
// `from.helper import(value)` and `from\t.helper import value` are the same
// import as `from .helper import value`.
func ParseImport(s Stmt) (Import, bool) {
	text := strings.TrimLeft(s.Text, pySpace)
	if rest, ok := cutKeyword(text, "import"); ok {
		if strings.TrimLeft(rest, pySpace) == rest {
			return Import{}, false // `import(` and `import*` are not Python
		}
		names, star := parseNameList(rest)
		return Import{Kind: ImportAbsolute, Names: names, Star: star, Stmt: s}, true
	}
	rest, ok := cutKeyword(text, "from")
	if !ok {
		return Import{}, false
	}

	// Leading dots, which may be spaced apart: `from . . x` is level 2.
	level := 0
	for {
		rest = strings.TrimLeft(rest, pySpace)
		if !strings.HasPrefix(rest, ".") {
			break
		}
		level++
		rest = rest[1:]
	}

	// Dotted module name, then the import keyword. `import` cannot be a
	// module name, so meeting it ends the name: that is what makes
	// `from .import x` and `from . import x` parse.
	var parts []string
	for {
		rest = strings.TrimLeft(rest, pySpace)
		if tail, ok := cutKeyword(rest, "import"); ok {
			rest = tail
			break
		}
		if len(parts) > 0 {
			if !strings.HasPrefix(rest, ".") {
				return Import{}, false
			}
			rest = strings.TrimLeft(rest[1:], pySpace)
		}
		end := 0
		for end < len(rest) && isIdentByte(rest[end]) {
			end++
		}
		if !isIdentifier(rest[:end]) {
			return Import{}, false
		}
		parts = append(parts, rest[:end])
		rest = rest[end:]
	}
	if level == 0 && len(parts) == 0 {
		return Import{}, false
	}
	module := strings.Join(parts, ".")
	names, star := parseNameList(rest)

	im := Import{Level: level, Module: module, Names: names, Star: star, Stmt: s}
	switch {
	case module == "__future__" && level == 0:
		im.Kind = ImportFuture
	case level > 0:
		im.Kind = ImportRelative
	default:
		im.Kind = ImportFrom
	}
	return im, true
}

// pySpace is the whitespace Python allows between tokens on one line.
const pySpace = " \t\f"

// cutKeyword reports whether text starts with keyword as a whole word, and
// returns what follows it.
func cutKeyword(text, keyword string) (string, bool) {
	if !strings.HasPrefix(text, keyword) {
		return "", false
	}
	rest := text[len(keyword):]
	if rest != "" && isIdentByte(rest[0]) {
		return "", false
	}
	return rest, true
}

// parseNameList reads the comma-separated tail of an import statement,
// tolerating the parenthesised multi-line form the scanner has already joined.
func parseNameList(s string) ([]Name, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "(")
	s = strings.TrimSuffix(strings.TrimSpace(s), ")")

	var names []Name
	star := false
	for _, part := range strings.Split(s, ",") {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "*" {
			star = true
			continue
		}
		// A dotted name may be spaced (`os . path`); its pieces rejoin
		// without the spaces, up to an `as`.
		name, alias := "", ""
		for i, f := range fields {
			if f == "as" && i+1 < len(fields) {
				alias = fields[i+1]
				break
			}
			name += f
		}
		names = append(names, Name{Name: name, Alias: alias})
	}
	return names, star
}

// TopLevelBindings are the module-level names a statement defines, for
// collision detection across concatenated modules.
//
// Attribute and subscript targets (a.b = ..., a[0] = ...) mutate an existing
// object rather than binding a module name, so they are deliberately absent.
func TopLevelBindings(s Stmt) []string {
	text := s.Text
	switch {
	case strings.HasPrefix(text, "def "):
		return []string{identAfter(text, "def ")}
	case strings.HasPrefix(text, "async def "):
		return []string{identAfter(text, "async def ")}
	case strings.HasPrefix(text, "class "):
		return []string{identAfter(text, "class ")}
	}
	if im, ok := ParseImport(s); ok {
		if im.Kind == ImportFuture {
			return nil
		}
		return im.Bindings()
	}
	if name := typeAliasTarget(text); name != "" {
		return []string{name}
	}
	if names := clauseTargets(text); len(names) > 0 {
		return names
	}
	// `A = (b := 1)` binds both.
	return append(assignTargets(text), walrusTargets(text)...)
}

// clauseTargets covers the top-level statements that bind a name without an
// '=': a for loop's variable, a with block's alias, and an except clause's
// exception. They are rare at module level but bind exactly as a def does, so
// omitting them means a real collision goes unreported.
func clauseTargets(text string) []string {
	switch {
	case strings.HasPrefix(text, "for "):
		rest := text[len("for "):]
		idx := strings.Index(rest, " in ")
		if idx < 0 {
			return nil
		}
		return splitTargets(rest[:idx])
	case strings.HasPrefix(text, "with "), strings.HasPrefix(text, "async with "),
		strings.HasPrefix(text, "except "), strings.HasPrefix(text, "except* "):
		// Every `as NAME` in the clause; `with` may carry several.
		var out []string
		for _, part := range strings.Split(text, " as ")[1:] {
			name := strings.TrimSpace(part)
			end := 0
			for end < len(name) && isIdentByte(name[end]) {
				end++
			}
			if n := name[:end]; isIdentifier(n) {
				out = append(out, n)
			}
		}
		return out
	}
	return nil
}

// typeAliasTarget is the name a `type X = ...` alias (Python 3.12+) binds, or
// "" when text is not one. `type` is a soft keyword, so `type = 1` is an
// ordinary assignment and is left to assignTargets.
func typeAliasTarget(text string) string {
	rest, ok := cutKeyword(text, "type")
	if !ok || rest == "" || rest[0] != ' ' {
		return ""
	}
	rest = strings.TrimLeft(rest, pySpace)
	end := 0
	for end < len(rest) && isIdentByte(rest[end]) {
		end++
	}
	name := rest[:end]
	after := strings.TrimLeft(rest[end:], pySpace)
	isAssign := strings.HasPrefix(after, "=") && !strings.HasPrefix(after, "==")
	if !isIdentifier(name) || (!isAssign && !strings.HasPrefix(after, "[")) {
		return ""
	}
	return name
}

// walrusTargets covers `if (found := f()):` and friends at module level.
//
// String contents are text, so `":="` inside one is skipped. An f-string (or
// t-string) is the exception: its replacement fields are expressions, and a
// walrus there binds at module level. Where such a field ends is hard to tell
// without a real tokenizer (a field may reuse the outer quote since Python
// 3.12, and a format spec may hold a quote as a fill character), so from the
// first f-string on, the rest of the statement is searched with no string
// handling. That can only over-report, which refuses a bundle; it never lets
// a real collision through.
func walrusTargets(text string) []string {
	return walrusScan(text, true)
}

func walrusScan(text string, skipStrings bool) []string {
	var out []string
	for i := 0; i+1 < len(text); i++ {
		if c := text[i]; skipStrings && (c == '"' || c == '\'') {
			if isFormattedString(text, i) {
				return append(out, walrusScan(text[i:], false)...)
			}
			i = stringEnd(text, i) - 1
			continue
		}
		if text[i] != ':' || text[i+1] != '=' {
			continue
		}
		end := i
		for end > 0 && text[end-1] == ' ' {
			end--
		}
		start := end
		for start > 0 && isIdentByte(text[start-1]) {
			start--
		}
		if n := text[start:end]; isIdentifier(n) {
			out = append(out, n)
		}
	}
	return out
}

// stringEnd is the index just past the closing quote of the plain (not
// formatted) string literal opening at text[i]. A backslash always takes the
// next byte with it, in raw strings too (r"\"" is one string), so the closing
// quote is never one that was escaped. An unterminated literal runs to the end
// of text.
func stringEnd(text string, i int) int {
	q := text[i]
	n := 1
	if i+2 < len(text) && text[i+1] == q && text[i+2] == q {
		n = 3
	}
	closing := strings.Repeat(string(q), n)
	for j := i + n; j < len(text); j++ {
		if text[j] == '\\' {
			j++
			continue
		}
		if strings.HasPrefix(text[j:], closing) {
			return j + n
		}
	}
	return len(text)
}

// isFormattedString reports whether the literal opening at text[i] has an f or
// t among its prefix letters (f"", rf"", Fr"", t""). The prefix must start a
// token: in `if"x"` the f belongs to the keyword.
func isFormattedString(text string, i int) bool {
	j := i
	for j > 0 && strings.IndexByte("rRbBuUfFtT", text[j-1]) >= 0 {
		j--
	}
	if j > 0 && isIdentByte(text[j-1]) {
		return false
	}
	return strings.ContainsAny(text[j:i], "fFtT")
}

// splitTargets pulls plain identifiers out of a possibly-tupled target list.
func splitTargets(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		name := strings.TrimSpace(strings.Trim(strings.TrimSpace(part), "()[]*"))
		if isIdentifier(name) {
			out = append(out, name)
		}
	}
	return out
}

// identAfter reads the identifier following a keyword.
func identAfter(text, keyword string) string {
	rest := strings.TrimSpace(text[len(keyword):])
	end := 0
	for end < len(rest) && isIdentByte(rest[end]) {
		end++
	}
	return rest[:end]
}

// assignTargets extracts names bound by a top-level assignment, covering the
// plain, annotated, tuple and chained forms.
func assignTargets(text string) []string {
	eq := topLevelAssign(text)
	if eq < 0 {
		return nil
	}
	lhs := text[:eq]

	// Chained assignment: every segment left of the final value is a target.
	var out []string
	for _, segment := range strings.Split(lhs, "=") {
		// Annotated form: the type follows a colon and binds nothing.
		if colon := strings.IndexByte(segment, ':'); colon >= 0 {
			segment = segment[:colon]
		}
		for _, target := range strings.Split(segment, ",") {
			name := strings.TrimSpace(strings.Trim(strings.TrimSpace(target), "()[]*"))
			if name == "" || !isIdentifier(name) {
				continue
			}
			out = append(out, name)
		}
	}
	return out
}

// topLevelAssign returns the index of the assignment '=' that separates
// targets from the value, or -1 if the statement assigns nothing.
//
// It returns the *last* such '=' so that chained assignment (A = B = 1) keeps
// every target on the left; taking the first silently drops all but one.
// Comparisons are stepped over rather than rejected, because `A = B == C` is a
// perfectly good binding, while an augmented operator rebinds an existing name
// and introduces none.
func topLevelAssign(text string) int {
	depth := 0
	last := -1
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			switch c {
			case '\\':
				i++
			case quote:
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '=':
			if depth != 0 {
				continue
			}
			if i+1 < len(text) && text[i+1] == '=' {
				i++ // comparison; step over both characters
				continue
			}
			if i > 0 && strings.IndexByte("=!<>+-*/%&|^@", text[i-1]) >= 0 {
				return -1 // augmented assignment rebinds, it does not bind
			}
			last = i
		}
	}
	return last
}

func isIdentifier(s string) bool {
	if s == "" || (s[0] >= '0' && s[0] <= '9') {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isIdentByte(s[i]) {
			return false
		}
	}
	return true
}

// isIdentByte accepts every non-ASCII byte, because Python identifiers may be
// non-ASCII (`from .café import x`) and the scanner works on UTF-8 bytes.
func isIdentByte(c byte) bool {
	return c == '_' || c >= 0x80 ||
		(c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9')
}

// ExternalImports are the non-relative module names a bundled artifact
// imports, deduplicated and sorted by root.
//
// After flattening there are no relative imports left, so everything returned
// is a real module the runtime will have to resolve. Roots only: `os.path` is
// reported as `os`, because that is the granularity the allowlist works at.
func ExternalImports(code string) []string {
	seen := map[string]bool{}
	var out []string
	for _, stmt := range Scan(code) {
		if !stmt.TopLevel() {
			continue
		}
		im, ok := ParseImport(stmt)
		if !ok || (im.Kind != ImportAbsolute && im.Kind != ImportFrom) {
			continue
		}
		for _, module := range importedModules(im) {
			root := module
			if i := strings.IndexByte(root, '.'); i >= 0 {
				root = root[:i]
			}
			if root == "" || seen[root] {
				continue
			}
			seen[root] = true
			out = append(out, root)
		}
	}
	sort.Strings(out)
	return out
}

// importedModules is the module names a statement loads. `import a.b` loads
// a.b even though it binds a, and `from a.b import c` loads a.b.
func importedModules(im Import) []string {
	if im.Kind == ImportFrom {
		return []string{im.Module}
	}
	out := make([]string, 0, len(im.Names))
	for _, n := range im.Names {
		out = append(out, n.Name)
	}
	return out
}
