package bundle

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

// mapFS builds an in-memory package. Keys are paths under the functions
// directory; values are file bodies.
func mapFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for p, body := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

// wantErr bundles and requires failure, returning the message.
func wantErr(t *testing.T, files map[string]string) string {
	t.Helper()
	res, err := Bundle(mapFS(files), "fn/main.py", Options{})
	if err == nil {
		t.Fatalf("expected an error, got a bundle:\n%s", res.Code)
	}
	return err.Error()
}

func mustContain(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Fatalf("error %q does not mention %q", got, w)
		}
	}
}

// Two modules defining the same name: concatenation would silently let the
// later one win.
func TestCollisionIsReportedWithBothLocations(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "from .a import a\nfrom .b import b\n\n\ndef run():\n    return a() + b()\n",
		"fn/a.py":    "def clean(s):\n    return s\n\n\ndef a():\n    return clean(1)\n",
		"fn/b.py":    "def clean(s):\n    return s\n\n\ndef b():\n    return clean(2)\n",
	})
	mustContain(t, msg, "clean", "fn/a.py", "fn/b.py", "rename")
}

// An alias occupies a name exactly as a definition does.
func TestAliasCollidesWithDefinition(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "from .a import helper as fetch\nfrom .b import fetch as other\n\n\ndef run():\n    return fetch, other\n",
		"fn/a.py":    "def helper():\n    return 1\n",
		"fn/b.py":    "def fetch():\n    return 2\n",
	})
	mustContain(t, msg, "fetch")
}

// The same name imported unaliased by two modules is one definition, not a
// collision. A naive binding count reports every shared helper as conflicting.
func TestSharedHelperImportedTwiceIsNotACollision(t *testing.T) {
	res, err := Bundle(mapFS(map[string]string{
		"fn/main.py":   "from .a import a\nfrom .b import b\n\n\ndef run():\n    return a() + b()\n",
		"fn/a.py":      "from .shared import shared\n\n\ndef a():\n    return shared()\n",
		"fn/b.py":      "from .shared import shared\n\n\ndef b():\n    return shared()\n",
		"fn/shared.py": "def shared():\n    return 1\n",
	}), "fn/main.py", Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n := strings.Count(res.Code, "def shared()"); n != 1 {
		t.Fatalf("shared emitted %d times, want 1", n)
	}
}

func TestImportCycleIsReported(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "from .a import a\n\n\ndef run():\n    return a()\n",
		"fn/a.py":    "from .b import b\n\n\ndef a():\n    return b()\n",
		"fn/b.py":    "from .a import a\n\n\ndef b():\n    return a()\n",
	})
	mustContain(t, msg, "cycle", "fn/a.py", "fn/b.py")
}

func TestSelfImportIsReportedAsCycle(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "from .main import run\n\n\ndef run():\n    return 1\n",
	})
	mustContain(t, msg, "cycle")
}

func TestStarImportIsRejected(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":    "from .helpers import *\n\n\ndef run():\n    return 1\n",
		"fn/helpers.py": "def h():\n    return 1\n",
	})
	mustContain(t, msg, "star", "explicitly")
}

// `from . import mod` then `mod.f()` needs the module to survive as an object,
// which flattening cannot provide. The message has to name the alternative.
func TestFromDotImportIsRejectedWithAFix(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":  "from . import parse\n\n\ndef run():\n    return parse.clean(1)\n",
		"fn/parse.py": "def clean(s):\n    return s\n",
	})
	mustContain(t, msg, "from .parse import")
}

func TestRelativeImportInsideFunctionIsRejected(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":  "def run():\n    from .parse import clean\n    return clean(1)\n",
		"fn/parse.py": "def clean(s):\n    return s\n",
	})
	mustContain(t, msg, "indented", "top of the file")
}

// An absolute import inside a function is harmless where it is: it needs no
// rewriting, so there is no reason to reject it.
func TestAbsoluteImportInsideFunctionIsAllowed(t *testing.T) {
	if _, err := Bundle(mapFS(map[string]string{
		"fn/main.py": "def run():\n    import json\n    return json.dumps({})\n",
	}), "fn/main.py", Options{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNonAnnotationsFutureImportIsRejected(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "from __future__ import division\n\n\ndef run():\n    return 1\n",
	})
	mustContain(t, msg, "__future__")
}

func TestMissingModuleIsReported(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "from .nope import x\n\n\ndef run():\n    return x\n",
	})
	mustContain(t, msg, "fn/nope.py")
}

// Climbing above the functions directory has no meaning; it must not silently
// resolve to something outside the tree.
func TestImportAboveRootIsReported(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "from ...outside import x\n\n\ndef run():\n    return x\n",
	})
	mustContain(t, msg, "above the functions directory")
}

func TestMissingEntrypointIsReported(t *testing.T) {
	_, err := Bundle(mapFS(map[string]string{"fn/other.py": "x = 1\n"}), "fn/main.py", Options{})
	if err == nil {
		t.Fatal("expected an error")
	}
	mustContain(t, err.Error(), "fn/main.py")
}

// Errors carry a location so the message can be acted on without searching.
func TestErrorCarriesPathAndLine(t *testing.T) {
	_, err := Bundle(mapFS(map[string]string{
		"fn/main.py":    "import requests\n\nfrom .helpers import *\n",
		"fn/helpers.py": "def h():\n    return 1\n",
	}), "fn/main.py", Options{})
	if err == nil {
		t.Fatal("expected an error")
	}
	be, ok := err.(*Error)
	if !ok {
		t.Fatalf("error is %T, want *bundle.Error", err)
	}
	if be.Path != "fn/main.py" || be.Line != 3 {
		t.Fatalf("location = %s:%d, want fn/main.py:3", be.Path, be.Line)
	}
}

// `import json; import re` used to parse as a single import of a module named
// "json;", drop the whole line, and never hoist re — a NameError from an
// artifact that compiled and passed upload validation.
func TestSemicolonSeparatedImportsAreRejected(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "import json; import re\n\n\ndef run():\n    return json, re\n",
	})
	mustContain(t, msg, "own line")
}

func TestImportSharingALineWithCodeIsRejected(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "import json; x = 1\n\n\ndef run():\n    return x\n",
	})
	mustContain(t, msg, "own line")
}

// Semicolons elsewhere are fine; only imports constrain the rewriter.
func TestSemicolonInOrdinaryCodeIsAllowed(t *testing.T) {
	res, err := Bundle(mapFS(map[string]string{
		"fn/main.py": "A = 1; B = 2\n\n\ndef run():\n    return A + B\n",
	}), "fn/main.py", Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Code, "A = 1; B = 2") {
		t.Fatalf("line altered:\n%s", res.Code)
	}
}

// Collisions must be caught for names bound without an '=' too.
func TestClauseBoundNamesCollide(t *testing.T) {
	for _, b := range []struct{ name, src string }{
		{"for", "for item in [1]:\n    pass\n"},
		{"with", "with open(\"f\") as item:\n    pass\n"},
		{"walrus", "if (item := 1):\n    pass\n"},
	} {
		t.Run(b.name, func(t *testing.T) {
			msg := wantErr(t, map[string]string{
				"fn/main.py": "from .a import a\nfrom .b import b\n\n\ndef run():\n    return a() + b()\n",
				"fn/a.py":    b.src + "\n\ndef a():\n    return 1\n",
				"fn/b.py":    "item = 2\n\n\ndef b():\n    return item\n",
			})
			mustContain(t, msg, "item")
		})
	}
}

func TestPackageImportIsRejectedWithAnExplanation(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":         "from .pkg import sub as alias\n\n\ndef run():\n    return alias\n",
		"fn/pkg/__init__.py": "",
		"fn/pkg/sub.py":      "def helper():\n    return 1\n",
	})
	mustContain(t, msg, "package", "from .pkg.<module> import")
}

// Two modules binding the same name to different imports: hoisting keeps both
// lines, and whichever sorts last wins for every module.
func TestConflictingAbsoluteImportsCollide(t *testing.T) {
	for _, c := range []struct{ name, a, b string }{
		{"import-as", "import json as codec\n", "import math as codec\n"},
		{"from-import", "from json import loads as parse\n", "from ast import parse\n"},
		{"import-vs-def", "import json\n", "def json():\n    return 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			msg := wantErr(t, map[string]string{
				"fn/main.py": "from .a import a\nfrom .b import b\n\n\ndef run():\n    return a() + b()\n",
				"fn/a.py":    c.a + "\n\ndef a():\n    return 1\n",
				"fn/b.py":    c.b + "\n\ndef b():\n    return 2\n",
			})
			mustContain(t, msg, "fn/a.py", "fn/b.py")
		})
	}
}

// The same import in two modules is one binding: `import json` everywhere is
// the normal case and must keep working.
func TestIdenticalAbsoluteImportsAreNotACollision(t *testing.T) {
	_, err := Bundle(mapFS(map[string]string{
		"fn/main.py": "import json as codec\nfrom os import path\nfrom .a import a\n\n\ndef run():\n    return a(), codec, path\n",
		"fn/a.py":    "import json as codec\nimport os.path as path\nif True:\n    import json as codec\n\n\ndef a():\n    return codec.dumps(1)\n",
	}), "fn/main.py", Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Names bound inside module-level blocks belong to the module just as much as
// column-zero ones do.
func TestModuleLevelBlockBindingsCollide(t *testing.T) {
	for _, c := range []struct{ name, src string }{
		{"if", "if True:\n    VALUE = 1\n"},
		{"try", "try:\n    VALUE = 1\nexcept ImportError:\n    pass\n"},
		{"except", "try:\n    pass\nexcept ImportError:\n    VALUE = 1\n"},
		{"with", "with open(__file__) as fh:\n    VALUE = 1\n"},
		{"for", "for _ in [1]:\n    VALUE = 1\n"},
		{"while", "while True:\n    VALUE = 1\n    break\n"},
		{"nested", "if True:\n    if True:\n        VALUE = 1\n"},
		{"def-in-if", "if True:\n    def VALUE():\n        return 1\n"},
		{"import-in-try", "try:\n    import json as VALUE\nexcept ImportError:\n    pass\n"},
		{"one-line-if", "if True: VALUE = 1\n"},
		{"one-line-semicolon", "if True: pass; VALUE = 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			msg := wantErr(t, map[string]string{
				"fn/main.py":   "from .helper import helper\n\nVALUE = 2\n\n\ndef run():\n    return helper()\n",
				"fn/helper.py": c.src + "\n\ndef helper():\n    return VALUE\n",
			})
			mustContain(t, msg, "VALUE", "fn/helper.py", "fn/main.py")
		})
	}
}

// Function and class bodies are their own scopes, including one-line ones.
func TestFunctionAndClassBodiesDoNotCollide(t *testing.T) {
	_, err := Bundle(mapFS(map[string]string{
		"fn/main.py": "from .helper import helper\n\nVALUE = 2\n\n\ndef run():\n    return helper()\n",
		"fn/helper.py": "if True:\n    def helper():\n        VALUE = 1\n        return VALUE\n\n\n" +
			"class Box:\n    VALUE = 3\n\n\ndef other(): VALUE = 4; return VALUE\n",
	}), "fn/main.py", Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A module-level match statement binds names through patterns the bundler
// cannot read, so in a multi-module bundle it is refused rather than guessed.
func TestModuleLevelMatchIsRejectedWhenBundling(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from .helper import helper\n\nVALUE = 2\n\n\ndef run():\n    return helper()\n",
		"fn/helper.py": "match 1:\n    case VALUE:\n        pass\n\n\ndef helper():\n    return VALUE\n",
	})
	mustContain(t, msg, "match", "fn/helper.py")
}

// A relative import in a one-line block is as impossible to flatten as one in
// an indented body.
func TestRelativeImportInOneLineBlockIsRejected(t *testing.T) {
	for _, src := range []string{
		"def run(): from .helper import value; return value\n",
		"def run(): pass; from .helper import value\n",
		"if True: from .helper import value\n\n\ndef run():\n    return value\n",
		"class Box: from .helper import value\n\n\ndef run():\n    return 1\n",
	} {
		t.Run(src, func(t *testing.T) {
			msg := wantErr(t, map[string]string{
				"fn/main.py":   src,
				"fn/helper.py": "value = 1\n",
			})
			mustContain(t, msg, "indented", "top of the file")
		})
	}
}

// An absolute import in a one-line function stays where it is.
func TestAbsoluteImportInOneLineFunctionIsAllowed(t *testing.T) {
	res, err := Bundle(mapFS(map[string]string{
		"fn/main.py": "def run(): import json; return json.dumps({})\n",
	}), "fn/main.py", Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Code, "def run(): import json; return json.dumps({})") {
		t.Fatalf("line altered:\n%s", res.Code)
	}
}

// failingFS fails every read with the given error.
type failingFS struct{ err error }

func (f failingFS) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: f.err}
}

// The read error is the cause; dropping it leaves a caller unable to tell a
// missing file from a permissions problem.
func TestReadErrorKeepsItsCause(t *testing.T) {
	_, err := Bundle(mapFS(map[string]string{
		"fn/main.py": "from .nope import x\n\n\ndef run():\n    return x\n",
	}), "fn/main.py", Options{})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("errors.Is(err, fs.ErrNotExist) = false for %v", err)
	}
	var be *Error
	if !errors.As(err, &be) || be.Path != "fn/nope.py" {
		t.Fatalf("error %v does not carry the module path", err)
	}

	_, err = Bundle(failingFS{fs.ErrPermission}, "fn/main.py", Options{})
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("errors.Is(err, fs.ErrPermission) = false for %v", err)
	}
	mustContain(t, err.Error(), "fn/main.py", "permission denied")
}

// The package hint survives alongside the cause.
func TestPackageImportErrorKeepsItsCause(t *testing.T) {
	_, err := Bundle(mapFS(map[string]string{
		"fn/main.py":    "from .pkg import sub\n\n\ndef run():\n    return sub\n",
		"fn/pkg/sub.py": "def sub():\n    return 1\n",
	}), "fn/main.py", Options{})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("errors.Is(err, fs.ErrNotExist) = false for %v", err)
	}
	mustContain(t, err.Error(), "package", "from .pkg.<module> import")
}

// A module sharing an import with another must not take the name over: a
// later rebind in either module is still checked against the other. (A later
// import rebinding it is refused earlier, by the hoisting rule.)
func TestRebindAfterSharedImportCollides(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "import json as codec\nfrom .helper import helper\ncodec = None\n\n\ndef run():\n    return helper()\n",
		"fn/helper.py": "import json as codec\n\n\ndef helper():\n    return codec.dumps(1)\n",
	})
	mustContain(t, msg, "codec", "fn/helper.py", "fn/main.py")
}

// An assignment whose value contains a walrus binds both names.
func TestAssignmentWithWalrusCollides(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from .helper import helper\n\nVALUE = 2\n\n\ndef run():\n    return helper()\n",
		"fn/helper.py": "if True:\n    VALUE = (other := 1)\n\n\ndef helper():\n    return VALUE\n",
	})
	mustContain(t, msg, "VALUE")
}

// Python identifiers may be non-ASCII, module names included.
func TestNonASCIIModuleNameIsFlattened(t *testing.T) {
	res, err := Bundle(mapFS(map[string]string{
		"fn/main.py": "from .café import value\n\n\ndef run():\n    return value\n",
		"fn/café.py": "value = 1\n",
	}), "fn/main.py", Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(res.Code, ".café") || !strings.Contains(res.Code, "value = 1") {
		t.Fatalf("helper not inlined:\n%s", res.Code)
	}
}

// wantOK bundles and requires success, returning the artifact.
func wantOK(t *testing.T, files map[string]string) string {
	t.Helper()
	res, err := Bundle(mapFS(files), "fn/main.py", Options{})
	if err != nil {
		t.Fatalf("expected a bundle, got %v", err)
	}
	return res.Code
}

// Hoisting moves column-zero imports above everything else and sorts them, so
// an import that rebinds a name the same module bound earlier would run first
// and lose. In the source `codec` ends up as json; sorted, it would be math.
func TestHoistedImportRebindingAnEarlierImportIsRefused(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "import math as codec\nimport json as codec\n\n\ndef run():\n    return codec.dumps(1)\n",
	})
	mustContain(t, msg, "fn/main.py:2", "codec", "line 1")
}

// The same hazard with an ordinary binding before the import: hoisted, the
// import would run first and the assignment would win.
func TestHoistedImportAfterAnAssignmentIsRefused(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "json = None\nimport json\n\n\ndef run():\n    return json.dumps(1)\n",
	})
	mustContain(t, msg, "fn/main.py:2", "json", "line 1")
}

// Rebinding after the import keeps its order once hoisted, and a repeated
// identical import changes nothing.
func TestRebindAfterHoistedImportIsAllowed(t *testing.T) {
	wantOK(t, map[string]string{
		"fn/main.py": "import json\nimport json\njson = json\n\n\ndef run():\n    return json.dumps(1)\n",
	})
}

// `:=` inside an ordinary string is text, not an assignment expression, so it
// must not be reported as binding a name.
func TestWalrusInsideAStringIsNotABinding(t *testing.T) {
	wantOK(t, map[string]string{
		"fn/main.py":   "from .helper import helper\n\nstatus = 1\n\n\ndef run():\n    return helper(), status\n",
		"fn/helper.py": "MESSAGE = \"status := ready\"\nOTHER = '''status := x'''\nRAW = r'status := \\' '\n\n\ndef helper():\n    return MESSAGE, OTHER, RAW\n",
	})
}

// A walrus in an f-string replacement field does bind at module level.
func TestWalrusInsideAnFStringFieldIsABinding(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from .helper import helper\n\nstatus = 1\n\n\ndef run():\n    return helper(), status\n",
		"fn/helper.py": "MESSAGE = f\"{(status := 2)}\"\n\n\ndef helper():\n    return MESSAGE\n",
	})
	mustContain(t, msg, "status", "fn/helper.py", "fn/main.py")
}

// An apostrophe in an f-string's literal text is not a string delimiter, so
// it must not hide a walrus in a replacement field after it.
func TestWalrusAfterAnApostropheInAnFStringIsABinding(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from .helper import helper\n\nstatus = 1\n\n\ndef run():\n    return helper(), status\n",
		"fn/helper.py": "MESSAGE = f\"It's {(status := 2)}\"\n\n\ndef helper():\n    return MESSAGE\n",
	})
	mustContain(t, msg, "status", "fn/helper.py", "fn/main.py")
}

// A conditional import identical to the hoisted one must not hide the earlier
// assignment: hoisted, the import would still run before `json = None`.
func TestConditionalImportDoesNotHideAnEarlierBinding(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "json = None\nif False:\n    import json\nimport json\n\n\ndef run():\n    return json\n",
	})
	mustContain(t, msg, "fn/main.py:4", "json")
}

// Since Python 3.12 a replacement field may reuse the f-string's own quote.
// That quote does not end the f-string, so the walrus after it still binds.
func TestWalrusAfterAReusedQuoteInAnFStringFieldIsABinding(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from .helper import helper\n\nstatus = 1\n\n\ndef run():\n    return helper(), status\n",
		"fn/helper.py": "MESSAGE = f\"{ \"x\" and (status := 2)}\"\n\n\ndef helper():\n    return MESSAGE\n",
	})
	mustContain(t, msg, "status", "fn/helper.py", "fn/main.py")
}

// A quote in an f-string's format spec is a fill character, not a string, so
// it must not hide a walrus later in the statement.
func TestWalrusAfterAQuoteInAnFStringFormatSpecIsABinding(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from .helper import helper\n\nstatus = 1\n\n\ndef run():\n    return helper(), status\n",
		"fn/helper.py": "VALUE = (f\"{1:'>4}\", (status := 2))\n\n\ndef helper():\n    return VALUE\n",
	})
	mustContain(t, msg, "status", "fn/helper.py", "fn/main.py")
}

// `global NAME` in a function makes its assignments bind the module's NAME.
// Unbundled, helper's bump() sets helper.COUNT and main's COUNT stays 0;
// concatenated, both are one name and run() would return 5. The declaration
// counts at any depth of def or class, and in a one-line body.
func TestGlobalInFunctionCollides(t *testing.T) {
	main := "from .helper import bump\n\nCOUNT = 0\n\n\ndef run():\n    bump()\n    return COUNT\n"
	for name, helper := range map[string]string{
		"def":      "def bump():\n    global COUNT\n    COUNT = 5\n",
		"nested":   "class Counter:\n    def step(self):\n        def inner():\n            global COUNT\n            COUNT = 5\n        inner()\n\n\ndef bump():\n    Counter().step()\n",
		"one-line": "def bump(): global COUNT; COUNT = 5\n",
		"in-block": "def bump():\n    if True:\n        global OTHER, COUNT\n        COUNT = 5\n",
	} {
		t.Run(name, func(t *testing.T) {
			msg := wantErr(t, map[string]string{"fn/main.py": main, "fn/helper.py": helper})
			mustContain(t, msg, "COUNT", "fn/helper.py", "fn/main.py")
		})
	}
}

// A global declared in the module that defines the name is that module's own
// binding, so it is not a collision.
func TestGlobalOfOwnNameIsAllowed(t *testing.T) {
	wantOK(t, map[string]string{
		"fn/main.py":   "from .helper import bump\n\n\ndef run():\n    return bump()\n",
		"fn/helper.py": "COUNT = 0\n\n\ndef bump():\n    global COUNT\n    COUNT += 1\n    return COUNT\n",
	})
}

// A global can also rebind a name another module imported: unbundled,
// helper's reset() leaves main's json alone.
func TestGlobalRebindingAnotherModulesImportCollides(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "import json\nfrom .helper import reset\n\n\ndef run():\n    reset()\n    return json.dumps(1)\n",
		"fn/helper.py": "def reset():\n    global json\n    json = None\n",
	})
	mustContain(t, msg, "json", "fn/helper.py", "fn/main.py")
}

// An absolute star import binds names the bundler cannot know, so with more
// than one module there is no way to check them for collisions.
func TestAbsoluteStarImportIsRefusedWhenBundling(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"entrypoint": {
			"fn/main.py":   "from os.path import *\nfrom .helper import helper\n\n\ndef run():\n    return join(helper(), 'x')\n",
			"fn/helper.py": "def helper():\n    return 'a'\n",
		},
		"in-block": {
			"fn/main.py":   "from .helper import helper\n\n\ndef run():\n    return helper()\n",
			"fn/helper.py": "try:\n    from os.path import *\nexcept ImportError:\n    pass\n\n\ndef helper():\n    return join('a', 'x')\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			msg := wantErr(t, files)
			want := "fn/main.py:1"
			if name == "in-block" {
				want = "fn/helper.py:2"
			}
			mustContain(t, msg, want, "os.path", "explicitly")
		})
	}
}

// With one module there is nothing to collide with, so a star import stays.
func TestAbsoluteStarImportInASingleModuleIsAllowed(t *testing.T) {
	code := wantOK(t, map[string]string{
		"fn/main.py": "from os.path import *\n\n\ndef run():\n    return join('a', 'b')\n",
	})
	mustContain(t, code, "from os.path import *")
}

// A TYPE_CHECKING block never runs, so hoisting a later import of the same
// name above it changes nothing.
func TestTypeCheckingImportDoesNotBlockHoisting(t *testing.T) {
	for name, src := range map[string]string{
		"name":     "from typing import TYPE_CHECKING\n\nif TYPE_CHECKING:\n    import math as codec\nimport json as codec\n",
		"typing":   "import typing\n\nif typing.TYPE_CHECKING:\n    import math as codec\nimport json as codec\n",
		"one-line": "from typing import TYPE_CHECKING\n\nif TYPE_CHECKING: import math as codec\nimport json as codec\n",
		"nested":   "from typing import TYPE_CHECKING\n\nif TYPE_CHECKING:\n    try:\n        import math as codec\n    except ImportError:\n        codec = None\nimport json as codec\n",
		"before":   "import json as codec\nfrom typing import TYPE_CHECKING\n\nif TYPE_CHECKING:\n    import math as codec\nimport json as codec\n",
	} {
		t.Run(name, func(t *testing.T) {
			wantOK(t, map[string]string{"fn/main.py": src + "\n\ndef run():\n    return codec.dumps(1)\n"})
		})
	}
}

// Only the block under a TYPE_CHECKING that is typing's own is skipped: an
// else branch runs, and a module's own TYPE_CHECKING may be true. Code that
// sets the flag, or a star import that may rebind it, keeps the block counted.
func TestTypeCheckingLookalikesStillBlockHoisting(t *testing.T) {
	for name, src := range map[string]string{
		"else":      "from typing import TYPE_CHECKING\n\nif TYPE_CHECKING:\n    pass\nelse:\n    codec = None\nimport json as codec\n",
		"own-flag":  "TYPE_CHECKING = True\n\nif TYPE_CHECKING:\n    codec = None\nimport json as codec\n",
		"rebound":   "from typing import TYPE_CHECKING\nTYPE_CHECKING = True\n\nif TYPE_CHECKING:\n    codec = None\nimport json as codec\n",
		"condition": "from typing import TYPE_CHECKING\n\nif TYPE_CHECKING or True:\n    codec = None\nimport json as codec\n",
		"mutated":   "import typing\ntyping.TYPE_CHECKING = True\n\nif typing.TYPE_CHECKING:\n    codec = None\nimport json as codec\n",
		"star":      "import typing\nif True:\n    from flags import *\n\nif typing.TYPE_CHECKING:\n    codec = None\nimport json as codec\n",
	} {
		t.Run(name, func(t *testing.T) {
			msg := wantErr(t, map[string]string{"fn/main.py": src + "\n\ndef run():\n    return codec\n"})
			mustContain(t, msg, "codec")
		})
	}
}

// The cross-module check still sees TYPE_CHECKING bindings. Skipping it would
// let a runtime lookup of annotations (typing.get_type_hints, pydantic) find
// another module's definition under the name.
func TestTypeCheckingBindingsStillCollideAcrossModules(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from typing import TYPE_CHECKING\nfrom .helper import helper\n\nif TYPE_CHECKING:\n    from decimal import Decimal as Amount\n\n\ndef run() -> \"Amount\":\n    return helper()\n",
		"fn/helper.py": "Amount = float\n\n\ndef helper():\n    return Amount(1)\n",
	})
	mustContain(t, msg, "Amount", "fn/helper.py", "fn/main.py")
}

// Another bundled module can set typing's flag before the guarded block runs,
// and then the block runs after the hoisted import instead of before it.
func TestTypeCheckingSetByAnotherModuleStillBlocksHoisting(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from typing import TYPE_CHECKING\nfrom .helper import helper\n\nif TYPE_CHECKING:\n    codec = None\nimport json as codec\n\n\ndef run():\n    return codec, helper()\n",
		"fn/helper.py": "import typing\n\n\ndef helper():\n    return 1\n\n\nsetattr(typing, \"TYPE_CHECKING\", True)\n",
	})
	mustContain(t, msg, "codec")
}

// A regular package (a directory with __init__.py) takes precedence over a
// module of the same name, so `from .pkg import sub` imports the package even
// when pkg.py exists. Inlining pkg.py instead left `helper = sub` unbound.
func TestPackageTakesPrecedenceOverSameNamedModule(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":         "from .pkg import sub as helper\n\n\ndef run():\n    return helper.go()\n",
		"fn/pkg.py":          "X = 1\n",
		"fn/pkg/__init__.py": "",
		"fn/pkg/sub.py":      "def go():\n    return 1\n",
	})
	mustContain(t, msg, "fn/main.py:1", "cannot inline a package", "fn/pkg/__init__.py", "from .pkg.<module> import")
}

// A namespace directory (no __init__.py) loses to a module of the same name,
// as in Python: pkg.py is the target, and it has no `sub`, so Python raises
// ImportError. The bundle must refuse rather than emit `helper = sub`.
func TestModuleShadowingNamespaceDirectoryIsChecked(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":    "from .pkg import sub as helper\n\n\ndef run():\n    return helper.go()\n",
		"fn/pkg.py":     "X = 1\n",
		"fn/pkg/sub.py": "def go():\n    return 1\n",
	})
	mustContain(t, msg, "fn/main.py:1", `"sub"`, "fn/pkg.py", "fn/pkg directory")
}

// Every name a relative import asks for must be bound at the target's module
// scope, aliased or not; otherwise Python raises ImportError where the bundle
// would raise NameError, or run with the name missing.
func TestImportedNameMustBeBoundInTarget(t *testing.T) {
	for name, main := range map[string]string{
		"plain":   "from .helper import missing\n\n\ndef run():\n    return missing()\n",
		"aliased": "from .helper import value, missing as m\n\n\ndef run():\n    return m()\n",
	} {
		t.Run(name, func(t *testing.T) {
			msg := wantErr(t, map[string]string{
				"fn/main.py":   main,
				"fn/helper.py": "value = 1\n\n\ndef other():\n    return value\n",
			})
			mustContain(t, msg, "fn/main.py:1", `"missing"`, "fn/helper.py")
		})
	}
}

// Names the target binds count however they are bound: a def imported under
// an alias, its own absolute import, a re-exported relative import, a
// module-level block, and a global set by a function the module calls.
func TestImportedNamesBoundInTargetAreAccepted(t *testing.T) {
	code := wantOK(t, map[string]string{
		"fn/main.py": "from .helper import go as helper_go, json, shared, VALUE, COUNT, dumps as encode\n\n\n" +
			"def run():\n    return helper_go(), json, shared, VALUE, COUNT, encode\n",
		"fn/helper.py": "import json\nfrom json import dumps\nfrom .shared import shared\n\n" +
			"try:\n    VALUE = 1\nexcept ImportError:\n    VALUE = 2\n\n\n" +
			"def go():\n    return 1\n\n\ndef bump():\n    global COUNT\n    COUNT = 1\n\n\nbump()\n",
		"fn/shared.py": "def shared():\n    return 1\n",
	})
	mustContain(t, code, "helper_go = go", "encode = dumps", "import json", "from json import dumps")
	if got := runArtifact(t, code, `ns["run"]()[4]`); got != "1" {
		t.Fatalf("COUNT = %q, want 1", got)
	}
}

// A re-exported name must exist where it is re-exported from as well.
func TestReExportedNameMustBeBoundInItsSource(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py":   "from .helper import shared\n\n\ndef run():\n    return shared()\n",
		"fn/helper.py": "from .shared import shared\n",
		"fn/shared.py": "def other():\n    return 1\n",
	})
	mustContain(t, msg, "fn/helper.py:1", `"shared"`, "fn/shared.py")
}

// A name bound only under typing's TYPE_CHECKING is never bound at run time,
// so importing it fails in Python and is refused here. An unrelated mention
// of TYPE_CHECKING, which makes hoisting conservative, changes nothing.
func TestImportedNameBoundOnlyUnderTypeCheckingIsRefused(t *testing.T) {
	for name, extra := range map[string]string{
		"plain":             "",
		"unrelated-mention": "NOTE = \"TYPE_CHECKING\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			msg := wantErr(t, map[string]string{
				"fn/main.py":   "from .helper import Decimal\n\n\ndef run():\n    return Decimal(1)\n",
				"fn/helper.py": "from typing import TYPE_CHECKING\n\nif TYPE_CHECKING:\n    from decimal import Decimal\n" + extra,
			})
			mustContain(t, msg, "fn/main.py:1", `"Decimal"`, "fn/helper.py")
		})
	}
}

// A target whose names cannot be known (an absolute star import, a
// module-level match) is refused outright, never assumed to bind what is
// asked of it.
func TestImportFromAModuleWithUnknowableNamesIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ helper, want string }{
		"star":  {"from os.path import *\n", "os.path"},
		"match": {"match 1:\n    case join:\n        pass\n", "match"},
	} {
		t.Run(name, func(t *testing.T) {
			msg := wantErr(t, map[string]string{
				"fn/main.py":   "from .helper import join\n\n\ndef run():\n    return join('a', 'b')\n",
				"fn/helper.py": c.helper,
			})
			mustContain(t, msg, "fn/helper.py", c.want)
		})
	}
}

// The name a __future__ import binds is a compiler feature the bundle hoists to
// its top, not a value of the module. Importing it from a helper is refused:
// another module's definition of the name would win once hoisted, and an alias
// of it would not survive.
func TestFutureAnnotationsNameIsNotImportable(t *testing.T) {
	for _, imp := range []string{"from .helper import annotations\n", "from .helper import annotations as feature\n"} {
		msg := wantErr(t, map[string]string{
			"fn/main.py":   imp + "\n\ndef run():\n    return 1\n",
			"fn/helper.py": "from __future__ import annotations\n\n\ndef helper() -> int:\n    return 1\n",
		})
		mustContain(t, msg, "fn/main.py:1", "annotations", "__future__")
	}
}

// The bundle keeps one plain `from __future__ import annotations`, so an alias
// would be dropped and leave its name unbound.
func TestAliasedFutureImportIsRefused(t *testing.T) {
	msg := wantErr(t, map[string]string{
		"fn/main.py": "from __future__ import annotations as ann\n\n\ndef run():\n    return ann\n",
	})
	mustContain(t, msg, "fn/main.py:1", "__future__", "alias")
}
