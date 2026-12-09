package bundle

import "strings"

// placement says where a statement runs, which decides both whether its
// bindings land in the module namespace and whether a relative import in it
// can be flattened.
type placement struct {
	// module is true when the statement runs in the module namespace: at
	// column zero, or inside if/try/with/for/while/match blocks at module
	// level, but not inside a def or class body.
	module bool
	// nested is true when the statement is inside any block, either indented
	// or after `header:` on the same line. Emission works on whole lines, so a
	// nested relative import cannot be removed.
	nested bool
	// guard is 1 + the index of the outermost module-level
	// `if TYPE_CHECKING:` (or `if typing.TYPE_CHECKING:`) whose suite holds
	// the statement, or 0. Whether that condition really is typing's flag is
	// decided by checkCollisions, which knows what the name is bound to.
	guard int
	// opensGuard is true for the `if TYPE_CHECKING:` header that guard
	// points at; a one-line body after its colon is guarded too.
	opensGuard bool
}

// place assigns a placement to every statement.
//
// Blocks are tracked by indentation, the way Python itself delimits them: a
// header ending in ':' opens a block that lasts until a statement at the same
// or a lower indent. A header with its body on the same line (`if x: a; b`)
// opens a suite that covers the rest of that line, which the scanner has split
// at the semicolons.
func place(stmts []Stmt) []placement {
	type block struct {
		indent int
		scope  bool // a def or class body: names bound here are not module names
		guard  int  // see placement.guard
	}
	var stack []block
	out := make([]placement, len(stmts))

	// The one-line suite the previous statement opened or continued, if any.
	suiteLine := -1
	suiteScope := false
	suiteGuard := 0

	for i, s := range stmts {
		if suiteLine >= 0 && s.StartLine == suiteLine {
			out[i] = placement{module: !suiteScope, nested: true, guard: suiteGuard}
			suiteLine = s.EndLine
			continue
		}
		suiteLine = -1

		for len(stack) > 0 && stack[len(stack)-1].indent >= s.Indent {
			stack = stack[:len(stack)-1]
		}
		inScope := false
		guard := 0
		for _, b := range stack {
			inScope = inScope || b.scope
		}
		if len(stack) > 0 {
			guard = stack[len(stack)-1].guard
		}
		out[i] = placement{module: !inScope, nested: s.Indent > 0, guard: guard}

		h, ok := splitHeader(s.Text)
		if !ok {
			continue
		}
		// Only the if suite: an else or elif after it is a header of its
		// own at the same indent, which closes this block.
		inner := guard
		if inner == 0 && !inScope && typeCheckingFlag(h) != "" {
			inner = i + 1
			out[i].opensGuard = true
		}
		if h.body == "" {
			stack = append(stack, block{indent: s.Indent, scope: h.scope, guard: inner})
		} else {
			suiteLine = s.EndLine
			suiteScope = inScope || h.scope
			suiteGuard = inner
		}
	}
	return out
}

// typeCheckingFlag is the condition of an `if` header that is exactly
// `TYPE_CHECKING` or `typing.TYPE_CHECKING`, spaces aside, or "".
func typeCheckingFlag(h header) string {
	rest, ok := cutKeyword(h.text, "if")
	if !ok {
		return ""
	}
	switch cond := strings.Join(strings.Fields(rest), ""); cond {
	case "TYPE_CHECKING", "typing.TYPE_CHECKING":
		return cond
	}
	return ""
}

// header is a compound statement's header split from a body that shares its
// line.
type header struct {
	text  string // up to, not including, the colon
	body  string // what follows the colon; "" when the body is an indented block
	scope bool   // def or class: the body is its own namespace
	match bool   // match or case: binds names through patterns
}

// compoundKeywords open a block. `match` and `case` are soft keywords and are
// confirmed by the header colon closing the statement or being followed by a
// body.
var compoundKeywords = []string{
	"if", "elif", "else", "try", "except", "finally", "with", "for", "while",
	"def", "class", "async", "match", "case",
}

// splitHeader reports whether text is a compound statement header and, if so,
// splits it at the colon that ends the header.
func splitHeader(text string) (header, bool) {
	kw := ""
	for _, k := range compoundKeywords {
		if _, ok := cutKeyword(text, k); ok {
			kw = k
			break
		}
	}
	if kw == "" {
		return header{}, false
	}
	colon := headerColon(text)
	if colon < 0 {
		return header{}, false
	}
	h := header{
		text: strings.TrimSpace(text[:colon]),
		body: strings.TrimSpace(text[colon+1:]),
	}
	switch kw {
	case "def", "class":
		h.scope = true
	case "async":
		rest, _ := cutKeyword(text, "async")
		_, h.scope = cutKeyword(strings.TrimLeft(rest, pySpace), "def")
	case "match", "case":
		// `match = 1`, `match.group(1)` and `case: int = 1` are ordinary
		// statements that happen to start with the word.
		rest, _ := cutKeyword(text, kw)
		rest = strings.TrimLeft(rest, pySpace)
		if rest == "" || strings.IndexByte(":=.,)]}", rest[0]) >= 0 || strings.HasPrefix(h.text, kw+" =") {
			return header{}, false
		}
		if kw == "match" && h.body != "" {
			return header{}, false // a match block cannot share its line
		}
		h.match = true
	}
	return h, true
}

// headerColon is the index of the colon that ends a compound statement header,
// or -1. Colons inside brackets, strings and lambdas, and the walrus operator,
// are not it.
func headerColon(text string) int {
	depth := 0
	lambdas := 0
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
		case ':':
			if depth != 0 || (i+1 < len(text) && text[i+1] == '=') {
				continue
			}
			if lambdas > 0 {
				lambdas--
				continue
			}
			return i
		default:
			if depth == 0 && (i == 0 || !isIdentByte(text[i-1])) {
				if _, ok := cutKeyword(text[i:], "lambda"); ok {
					lambdas++
					i += len("lambda") - 1
				}
			}
		}
	}
	return -1
}
