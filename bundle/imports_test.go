package bundle

import (
	"strings"
	"testing"
)

// parseOne scans a single statement and parses it as an import.
func parseOne(t *testing.T, src string) Import {
	t.Helper()
	stmts := Scan(src)
	if len(stmts) != 1 {
		t.Fatalf("expected 1 statement from %q, got %d", src, len(stmts))
	}
	im, ok := ParseImport(stmts[0])
	if !ok {
		t.Fatalf("%q did not parse as an import", src)
	}
	return im
}

func TestParseImportAbsolute(t *testing.T) {
	im := parseOne(t, "import requests\n")
	if im.Kind != ImportAbsolute {
		t.Fatalf("kind = %v", im.Kind)
	}
	if len(im.Names) != 1 || im.Names[0].Name != "requests" {
		t.Fatalf("names = %+v", im.Names)
	}
}

func TestParseImportDottedBindsFirstSegment(t *testing.T) {
	im := parseOne(t, "import os.path\n")
	if got := im.Names[0].Binding(); got != "os" {
		t.Fatalf("binding = %q, want %q", got, "os")
	}
}

func TestParseImportAliasBindsAlias(t *testing.T) {
	im := parseOne(t, "import numpy.linalg as la\n")
	if got := im.Names[0].Binding(); got != "la" {
		t.Fatalf("binding = %q, want %q", got, "la")
	}
}

func TestParseImportMultipleNames(t *testing.T) {
	im := parseOne(t, "import json, re as regex\n")
	if len(im.Names) != 2 {
		t.Fatalf("names = %+v", im.Names)
	}
	if im.Names[0].Binding() != "json" || im.Names[1].Binding() != "regex" {
		t.Fatalf("bindings = %v", im.Bindings())
	}
}

func TestParseFromImport(t *testing.T) {
	im := parseOne(t, "from pydantic import BaseModel\n")
	if im.Kind != ImportFrom {
		t.Fatalf("kind = %v", im.Kind)
	}
	if im.Module != "pydantic" || im.Level != 0 {
		t.Fatalf("module = %q level = %d", im.Module, im.Level)
	}
}

func TestParseRelativeImportLevels(t *testing.T) {
	one := parseOne(t, "from .parse import f\n")
	if one.Kind != ImportRelative || one.Level != 1 || one.Module != "parse" {
		t.Fatalf("got kind=%v level=%d module=%q", one.Kind, one.Level, one.Module)
	}

	two := parseOne(t, "from .._shared.http import fetch\n")
	if two.Level != 2 || two.Module != "_shared.http" {
		t.Fatalf("level = %d module = %q", two.Level, two.Module)
	}
}

// `from . import mod` has no module part; the bundler rejects it, but the
// parser still has to represent it so the rejection can name it.
func TestParseFromDotImportHasEmptyModule(t *testing.T) {
	im := parseOne(t, "from . import parse\n")
	if im.Kind != ImportRelative || im.Level != 1 || im.Module != "" {
		t.Fatalf("got kind=%v level=%d module=%q", im.Kind, im.Level, im.Module)
	}
}

func TestParseStarImport(t *testing.T) {
	im := parseOne(t, "from .parse import *\n")
	if !im.Star {
		t.Fatal("star not detected")
	}
}

func TestParseFutureImport(t *testing.T) {
	im := parseOne(t, "from __future__ import annotations\n")
	if im.Kind != ImportFuture {
		t.Fatalf("kind = %v", im.Kind)
	}
}

func TestParseParenthesisedRelativeImport(t *testing.T) {
	im := parseOne(t, "from .parse import (\n    parse_rows,\n    clean as scrub,\n)\n")
	if len(im.Names) != 2 {
		t.Fatalf("names = %+v", im.Names)
	}
	if im.Names[0].Binding() != "parse_rows" || im.Names[1].Binding() != "scrub" {
		t.Fatalf("bindings = %v", im.Bindings())
	}
	if im.Names[1].Name != "clean" {
		t.Fatalf("aliased name = %q, want clean", im.Names[1].Name)
	}
}

func TestParseImportRejectsNonImports(t *testing.T) {
	for _, src := range []string{"x = 1\n", "def f():\n    pass\n", "important = 1\n"} {
		stmts := Scan(src)
		if _, ok := ParseImport(stmts[0]); ok {
			t.Fatalf("%q parsed as an import", src)
		}
	}
}

func bindingsOf(t *testing.T, src string) []string {
	t.Helper()
	stmts := Scan(src)
	if len(stmts) == 0 {
		t.Fatalf("no statements in %q", src)
	}
	return TopLevelBindings(stmts[0])
}

func TestTopLevelBindingsDefClass(t *testing.T) {
	if got := bindingsOf(t, "def clean(x):\n    return x\n"); !equal(got, []string{"clean"}) {
		t.Fatalf("got %q", got)
	}
	if got := bindingsOf(t, "async def fetch(x):\n    return x\n"); !equal(got, []string{"fetch"}) {
		t.Fatalf("got %q", got)
	}
	if got := bindingsOf(t, "class Response(BaseModel):\n    pass\n"); !equal(got, []string{"Response"}) {
		t.Fatalf("got %q", got)
	}
	if got := bindingsOf(t, "class Bare:\n    pass\n"); !equal(got, []string{"Bare"}) {
		t.Fatalf("got %q", got)
	}
}

func TestTopLevelBindingsAssignments(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{"TARGET = 1\n", []string{"TARGET"}},
		{"TARGET: str = \"x\"\n", []string{"TARGET"}},
		{"A, B = 1, 2\n", []string{"A", "B"}},
		{"A = B = 1\n", []string{"A", "B"}},
	}
	for _, tc := range cases {
		if got := bindingsOf(t, tc.src); !equal(got, tc.want) {
			t.Fatalf("%q: got %q, want %q", tc.src, got, tc.want)
		}
	}
}

// These bind nothing at module level. Counting them would produce phantom
// collisions between modules that merely mutate the same kind of object.
func TestTopLevelBindingsIgnoresNonBindingForms(t *testing.T) {
	for _, src := range []string{
		"obj.attr = 1\n",
		"items[0] = 1\n",
		"COUNT += 1\n",
		"if a == b:\n    pass\n",
		"print(\"x = 1\")\n",
	} {
		if got := bindingsOf(t, src); len(got) != 0 {
			t.Fatalf("%q bound %q, want nothing", src, got)
		}
	}
}

// A default argument containing '=' must not be read as an assignment target.
func TestTopLevelBindingsIgnoresEqualsInsideBrackets(t *testing.T) {
	if got := bindingsOf(t, "CONFIG = dict(a=1, b=2)\n"); !equal(got, []string{"CONFIG"}) {
		t.Fatalf("got %q", got)
	}
}

func TestTopLevelBindingsFutureImportBindsNothing(t *testing.T) {
	if got := bindingsOf(t, "from __future__ import annotations\n"); len(got) != 0 {
		t.Fatalf("got %q", got)
	}
}

func TestExternalImportsCollectsRootsOnly(t *testing.T) {
	code := `import requests
import os.path
from pydantic import BaseModel
from notte_sdk.types import os as notte_os
import json, re


def run():
    return 1
`
	got := ExternalImports(code)
	want := []string{"json", "notte_sdk", "os", "pydantic", "re", "requests"}
	if !equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// After flattening there are no relative imports left, but a stray one must
// not be reported as a module the runtime has to resolve.
func TestExternalImportsSkipsRelativeAndIndented(t *testing.T) {
	code := `from .parse import clean
import requests


def run():
    import json
    return clean(requests, json)
`
	if got := ExternalImports(code); !equal(got, []string{"requests"}) {
		t.Fatalf("got %q, want [requests]", got)
	}
}

func TestExternalImportsIgnoresDocstrings(t *testing.T) {
	code := "\"\"\"Doc.\n\nimport ghost\n\"\"\"\nimport requests\n\n\ndef run():\n    return 1\n"
	if got := ExternalImports(code); !equal(got, []string{"requests"}) {
		t.Fatalf("got %q, want [requests]", got)
	}
}

func TestExternalImportsDeduplicates(t *testing.T) {
	code := "import requests\nimport requests\nfrom requests import get\n\n\ndef run():\n    return 1\n"
	if got := ExternalImports(code); !equal(got, []string{"requests"}) {
		t.Fatalf("got %q", got)
	}
}

// Python accepts space, tab and form feed between tokens, and needs no space
// at all next to a dot, a bracket or a star.
func TestParseImportAcceptsPythonWhitespace(t *testing.T) {
	cases := []struct {
		src    string
		kind   ImportKind
		level  int
		module string
		names  []string
	}{
		{"from\t.helper import value\n", ImportRelative, 1, "helper", []string{"value"}},
		{"from .helper\timport\tvalue\n", ImportRelative, 1, "helper", []string{"value"}},
		{"from\f.helper import value as\tv\n", ImportRelative, 1, "helper", []string{"v"}},
		{"from .helper import\t(value)\n", ImportRelative, 1, "helper", []string{"value"}},
		{"from .helper import(value)\n", ImportRelative, 1, "helper", []string{"value"}},
		{"from.helper import value\n", ImportRelative, 1, "helper", []string{"value"}},
		{"from .import value\n", ImportRelative, 1, "", []string{"value"}},
		{"from . . helper import value\n", ImportRelative, 2, "helper", []string{"value"}},
		{"from ...helper import value\n", ImportRelative, 3, "helper", []string{"value"}},
		{"from os . path import join\n", ImportFrom, 0, "os.path", []string{"join"}},
		{"import\tjson\n", ImportAbsolute, 0, "", []string{"json"}},
		{"import\fjson ,\tre\tas\tregex\n", ImportAbsolute, 0, "", []string{"json", "regex"}},
		{"from\t__future__\timport\tannotations\n", ImportFuture, 0, "__future__", []string{"annotations"}},
	}
	for _, tc := range cases {
		t.Run(tc.src, func(t *testing.T) {
			im := parseOne(t, tc.src)
			if im.Kind != tc.kind || im.Level != tc.level || im.Module != tc.module {
				t.Fatalf("got kind=%v level=%d module=%q", im.Kind, im.Level, im.Module)
			}
			if got := im.Bindings(); !equal(got, tc.names) {
				t.Fatalf("bindings = %q, want %q", got, tc.names)
			}
		})
	}

	im := parseOne(t, "from .helper import*\n")
	if im.Kind != ImportRelative || !im.Star {
		t.Fatalf("star import: got kind=%v star=%v", im.Kind, im.Star)
	}
}

// Words that merely start with a keyword are not imports.
func TestParseImportNeedsAKeywordBoundary(t *testing.T) {
	for _, src := range []string{"importlib.reload(x)\n", "from_x = 1\n", "imported = 1\n", "fromage = 1\n"} {
		stmts := Scan(src)
		if _, ok := ParseImport(stmts[0]); ok {
			t.Fatalf("%q parsed as an import", src)
		}
	}
}

// End to end: a tab after `from` must still pull the helper in and drop the
// relative import.
func TestTabSeparatedRelativeImportIsFlattened(t *testing.T) {
	res, err := Bundle(mapFS(map[string]string{
		"fn/main.py":   "from\t.helper\timport\tvalue\n\n\ndef run():\n    return value\n",
		"fn/helper.py": "value = 1\n",
	}), "fn/main.py", Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(res.Code, ".helper") || !strings.Contains(res.Code, "value = 1") {
		t.Fatalf("helper not inlined:\n%s", res.Code)
	}
}

func TestTopLevelBindingsMoreForms(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{"def\tclean(x):\n    return x\n", []string{"clean"}},
		{"for\titem\tin [1]:\n    pass\n", []string{"item"}},
		{"with open(f)\tas\tfh:\n    pass\n", []string{"fh"}},
		{"A, *REST = 1, 2\n", []string{"A", "REST"}},
		{"type Alias = int\n", []string{"Alias"}},
		{"type Pair[T] = tuple[T, T]\n", []string{"Pair"}},
		{"type = 1\n", []string{"type"}},
	}
	for _, tc := range cases {
		if got := bindingsOf(t, tc.src); !equal(got, tc.want) {
			t.Fatalf("%q: got %q, want %q", tc.src, got, tc.want)
		}
	}
}
