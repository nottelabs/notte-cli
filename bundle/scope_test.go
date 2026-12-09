package bundle

import "testing"

func TestSplitHeader(t *testing.T) {
	cases := []struct {
		text, header, body string
		scope, match       bool
	}{
		{"if True:", "if True", "", false, false},
		{"if True: VALUE = 1", "if True", "VALUE = 1", false, false},
		{"else:", "else", "", false, false},
		{"def f(x: int = 1) -> dict[str, int]:", "def f(x: int = 1) -> dict[str, int]", "", true, false},
		{"def run(): return 1", "def run()", "return 1", true, false},
		{"async def run(): return 1", "async def run()", "return 1", true, false},
		{"async with lock: VALUE = 1", "async with lock", "VALUE = 1", false, false},
		{"class Box(Base, metaclass=M): pass", "class Box(Base, metaclass=M)", "pass", true, false},
		{"if (n := f()): pass", "if (n := f())", "pass", false, false},
		{"while n := f(): pass", "while n := f()", "pass", false, false},
		{"if check(lambda x: x): VALUE = 1", "if check(lambda x: x)", "VALUE = 1", false, false},
		{"if lambda: 0: pass", "if lambda: 0", "pass", false, false},
		{`if s == "a:b": pass`, `if s == "a:b"`, "pass", false, false},
		{"match command:", "match command", "", false, true},
		{"case Point(x=0): pass", "case Point(x=0)", "pass", false, true},
	}
	for _, tc := range cases {
		h, ok := splitHeader(tc.text)
		if !ok {
			t.Fatalf("%q: not a header", tc.text)
		}
		if h.text != tc.header || h.body != tc.body || h.scope != tc.scope || h.match != tc.match {
			t.Fatalf("%q: got %+v", tc.text, h)
		}
	}
}

// Statements that start with a block keyword's spelling without being one.
func TestSplitHeaderIgnoresNonHeaders(t *testing.T) {
	for _, text := range []string{
		"match = re.match(p, s)",
		"match.group(1)",
		"match: int = 1",
		"case = 1",
		"iffy = {1: 2}",
		"format = lambda x: x",
		"x = {1: 2}",
		"print(x) if y else z",
	} {
		if h, ok := splitHeader(text); ok {
			t.Fatalf("%q read as a header: %+v", text, h)
		}
	}
}

func TestPlace(t *testing.T) {
	src := "A = 1\n" + // module
		"if True:\n" + // module
		"    B = 1\n" + // module, nested
		"    def f():\n" + // module, nested
		"        C = 1\n" + // function
		"    D = 1\n" + // module, nested
		"class K:\n" + // module
		"    E = 1\n" + // class
		"def g(): F = 1; G = 2\n" + // module (the def), then function
		"if True: H = 1; I = 2\n" + // module, then module nested
		"J = 1\n" // module
	stmts := Scan(src)
	want := []placement{
		{module: true},
		{module: true},
		{module: true, nested: true},
		{module: true, nested: true},
		{module: false, nested: true},
		{module: true, nested: true},
		{module: true},
		{module: false, nested: true},
		{module: true},
		{module: false, nested: true},
		{module: true},
		{module: true, nested: true},
		{module: true},
	}
	got := place(stmts)
	if len(got) != len(want) {
		t.Fatalf("got %d placements for %q", len(got), texts(stmts))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("statement %d %q: got %+v, want %+v", i, stmts[i].Text, got[i], want[i])
		}
	}
}
