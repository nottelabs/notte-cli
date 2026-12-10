package project

import (
	"strings"
	"testing"
)

const fnBody = "def run():\n    return 1\n"

func discoverErr(t *testing.T, files map[string]string) error {
	t.Helper()
	_, _, err := DiscoverAll(loadCfg(t, files))
	return err
}

// A folder with project.toml is a project, and every function under it
// belongs to it, including a single-file one at the project's top.
func TestProjectMarkerMakesAFolderAProject(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/scrapers/project.toml":       "name = \"Scrapers\"\ndescription = \"Price scrapers\"\n",
		"functions/scrapers/amazon/main.py":     fnBody,
		"functions/scrapers/quick.py":           fnBody,
		"functions/scrapers/group/ebay/main.py": fnBody,
		"functions/hello/main.py":               fnBody,
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range fns {
		project := ""
		if f.Project != nil {
			project = f.Project.Name + "|" + f.Project.Dir + "|" + f.Project.Description
		}
		got[f.ID()] = project
	}
	want := map[string]string{
		"hello":           "",
		"scrapers/amazon": "Scrapers|scrapers|Price scrapers",
		"scrapers/quick":  "Scrapers|scrapers|Price scrapers",
		"scrapers/ebay":   "Scrapers|scrapers|Price scrapers",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for id, p := range want {
		if got[id] != p {
			t.Errorf("%s: got project %q, want %q", id, got[id], p)
		}
	}
}

// A folder without project.toml is still only a grouping folder, and a bare
// .py inside one is still not a function.
func TestGroupingFolderIsNotAProject(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/auth/bluesky/main.py": fnBody,
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(fns) != 1 || fns[0].Project != nil || fns[0].ID() != "bluesky" {
		t.Fatalf("got %+v", fns)
	}
}

// Names are unique per project, as on the server: two projects may each have
// a report, and a project's report does not clash with one outside projects.
func TestFunctionNamesAreUniquePerProject(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/a/project.toml":   "name = \"A\"\n",
		"functions/a/report/main.py": fnBody,
		"functions/b/project.toml":   "name = \"B\"\n",
		"functions/b/report/main.py": fnBody,
		"functions/report/main.py":   fnBody,
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatalf("the same name in different projects must be allowed: %v", err)
	}
	if len(fns) != 3 {
		t.Fatalf("got %d functions", len(fns))
	}
}

func TestDuplicateNameInsideOneProjectIsAnError(t *testing.T) {
	err := discoverErr(t, map[string]string{
		"functions/a/project.toml":     "name = \"A\"\n",
		"functions/a/x/report/main.py": fnBody,
		"functions/a/y/report/main.py": fnBody,
	})
	if err == nil || !strings.Contains(err.Error(), `"report"`) || !strings.Contains(err.Error(), "project") {
		t.Fatalf("got %v", err)
	}
}

// Outside projects the old rule stands: names are unique across the tree.
func TestDuplicateNameOutsideProjectsIsStillAnError(t *testing.T) {
	err := discoverErr(t, map[string]string{
		"functions/x/report/main.py": fnBody,
		"functions/y/report/main.py": fnBody,
	})
	if err == nil || !strings.Contains(err.Error(), `"report"`) {
		t.Fatalf("got %v", err)
	}
}

func TestProjectMarkerErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no name", map[string]string{
			"functions/a/project.toml": "description = \"x\"\n", "functions/a/f/main.py": fnBody,
		}, "needs a name"},
		{"blank name", map[string]string{
			"functions/a/project.toml": "name = \"  \"\n", "functions/a/f/main.py": fnBody,
		}, "needs a name"},
		{"unknown key", map[string]string{
			"functions/a/project.toml": "name = \"A\"\nnmae = \"typo\"\n", "functions/a/f/main.py": fnBody,
		}, "nmae"},
		{"too long", map[string]string{
			"functions/a/project.toml": "name = \"" + strings.Repeat("x", 81) + "\"\n", "functions/a/f/main.py": fnBody,
		}, "at most 80"},
		// 41 emoji are 82 UTF-16 code units, which is how the API counts.
		{"too long in UTF-16", map[string]string{
			"functions/a/project.toml": "name = \"" + strings.Repeat("😀", 41) + "\"\n", "functions/a/f/main.py": fnBody,
		}, "82 characters"},
		{"only JavaScript whitespace", map[string]string{
			"functions/a/project.toml": "name = \"\\uFEFF\\u3000 \"\n", "functions/a/f/main.py": fnBody,
		}, "needs a name"},
		{"same name after whitespace", map[string]string{
			"functions/a/project.toml": "name = \"Price  scrapers\"\n", "functions/a/f/main.py": fnBody,
			"functions/b/project.toml": "name = \"\\tprice scrapers \"\n", "functions/b/g/main.py": fnBody,
		}, "ignoring case"},
		{"nested", map[string]string{
			"functions/a/project.toml":   "name = \"A\"\n",
			"functions/a/b/project.toml": "name = \"B\"\n",
			"functions/a/b/f/main.py":    fnBody,
		}, "cannot be nested"},
		{"function directory", map[string]string{
			"functions/a/project.toml": "name = \"A\"\n", "functions/a/main.py": fnBody,
		}, "itself a function"},
		{"same name ignoring case", map[string]string{
			"functions/a/project.toml": "name = \"Scrapers\"\n", "functions/a/f/main.py": fnBody,
			"functions/b/project.toml": "name = \"scrapers\"\n", "functions/b/g/main.py": fnBody,
		}, "ignoring case"},
		{"functions dir itself", map[string]string{
			"functions/project.toml": "name = \"A\"\n", "functions/f/main.py": fnBody,
		}, "cannot be a project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := discoverErr(t, tc.files)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error containing %q, got %v", tc.want, err)
			}
		})
	}
}

// A [functions.<name>] block is keyed by name, which does not identify a
// function in a project. It is refused with the settings file to use.
func TestCentralBlockCannotConfigureAProjectFunction(t *testing.T) {
	err := discoverErr(t, map[string]string{
		"notte.toml":                 "[project]\nname=\"d\"\n\n[functions.report]\ndescription = \"x\"\n",
		"functions/a/project.toml":   "name = \"A\"\n",
		"functions/a/report/main.py": fnBody,
	})
	if err == nil || !strings.Contains(err.Error(), "a/report/function.toml") {
		t.Fatalf("got %v", err)
	}
}

// A project function's settings come from its own file, never from a
// [functions.<name>] block meant for a function of the same name elsewhere.
func TestProjectFunctionUsesItsSettingsFile(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"notte.toml":                       "[project]\nname=\"d\"\n\n[functions.report]\ndescription = \"top\"\n",
		"functions/report/main.py":         fnBody,
		"functions/a/project.toml":         "name = \"A\"\n",
		"functions/a/report/main.py":       fnBody,
		"functions/a/report/function.toml": "description = \"in A\"\n",
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fns {
		fc, err := cfg.FunctionConfigFor(f)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"report": "top", "a/report": "in A"}[f.ID()]
		if fc.Description != want {
			t.Errorf("%s: description %q, want %q", f.ID(), fc.Description, want)
		}
	}
}

// A target with a slash selects one function by its ID or its path, never a
// namesake elsewhere: a/report must not also deploy the report outside it.
func TestSelectWithProjects(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/a/project.toml":       "name = \"A\"\n",
		"functions/a/report/main.py":     fnBody,
		"functions/a/other/main.py":      fnBody,
		"functions/a/group/deep/main.py": fnBody,
		"functions/b/project.toml":       "name = \"B\"\n",
		"functions/b/report/main.py":     fnBody,
		"functions/report/main.py":       fnBody,
		"functions/auth/bluesky/main.py": fnBody,
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{
		"report":                         "a/report b/report report",
		"a/report":                       "a/report",
		"functions/a/report":             "a/report",
		"functions/a/report/main.py":     "a/report",
		"./functions/a/report/":          "a/report",
		"a/*":                            "a/deep a/other a/report",
		"functions/a/group/deep/main.py": "a/deep",
		"a/deep":                         "a/deep",
		"bluesky":                        "bluesky",
		"functions/auth/bluesky":         "bluesky",
		"functions/report":               "report",
	} {
		sel, err := Select(fns, target, "functions")
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		ids := make([]string, 0, len(sel))
		for _, f := range sel {
			ids = append(ids, f.ID())
		}
		if got := strings.Join(ids, " "); got != want {
			t.Errorf("Select(%q) = %q, want %q", target, got, want)
		}
	}
}

// The hint for a [functions.<name>] block names the settings file each
// function would really read, including <name>.toml for a single-file one and
// every project that has the name.
func TestCentralBlockHintNamesEverySettingsFile(t *testing.T) {
	err := discoverErr(t, map[string]string{
		"notte.toml":                "[project]\nname=\"d\"\n\n[functions.quick]\ndescription = \"x\"\n",
		"functions/a/project.toml":  "name = \"A\"\n",
		"functions/a/quick.py":      fnBody,
		"functions/b/project.toml":  "name = \"B\"\n",
		"functions/b/quick/main.py": fnBody,
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"functions/a/quick.toml", "functions/b/quick/function.toml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should name %s: %v", want, err)
		}
	}
}

// project.py at a project's top would read project.toml as its settings.
func TestProjectPyAtAProjectTopIsRefused(t *testing.T) {
	err := discoverErr(t, map[string]string{
		"functions/a/project.toml": "name = \"A\"\n",
		"functions/a/project.py":   fnBody,
	})
	if err == nil || !strings.Contains(err.Error(), "project.toml") {
		t.Fatalf("got %v", err)
	}
}

// At a project's top a lone login.py is a single-file function, as at the top
// of functions/, not half a connector.
func TestLoneLoginAtAProjectTopIsASingleFileFunction(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/a/project.toml": "name = \"A\"\n",
		"functions/a/login.py":     fnBody,
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(fns) != 1 || fns[0].ID() != "a/login" {
		t.Fatalf("got %+v", fns)
	}
}

// Typed as a path, a target is never widened to a bare name: ./quick.py is
// the single-file quick at the top, not every project's quick.
func TestPathTargetIsNeverABareName(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/quick.py":        fnBody,
		"functions/a/project.toml":  "name = \"A\"\n",
		"functions/a/quick/main.py": fnBody,
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"./quick.py", "quick.py", "functions/quick.py"} {
		sel, err := Select(fns, target, "functions")
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if len(sel) != 1 || sel[0].ID() != "quick" {
			t.Errorf("Select(%q) selected %d function(s), want only the top-level quick", target, len(sel))
		}
	}
}

// A project folder named like the functions directory makes functions/report
// both a path (the top-level report) and an ID (the project's). Refused
// rather than guessed; the longer path selects the project's.
func TestAmbiguousPathAndIDIsRefused(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/report/main.py":           fnBody,
		"functions/functions/project.toml":   "name = \"F\"\n",
		"functions/functions/report/main.py": fnBody,
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Select(fns, "functions/report", "functions"); err == nil || !strings.Contains(err.Error(), "names both") {
		t.Fatalf("want an ambiguity error, got %v", err)
	}
	sel, err := Select(fns, "functions/functions/report", "functions")
	if err != nil || len(sel) != 1 || sel[0].Project == nil {
		t.Fatalf("the longer path should select the project's report: %v %+v", err, sel)
	}
}

// A project folder may contain characters path.Match reads as a pattern.
func TestLiteralIDWithPatternCharacters(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/a[1]/project.toml":   "name = \"A1\"\n",
		"functions/a[1]/report/main.py": fnBody,
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sel, err := Select(fns, "a[1]/report", "functions")
	if err != nil || len(sel) != 1 || sel[0].ID() != "a[1]/report" {
		t.Fatalf("got %v %+v", err, sel)
	}
}

// A single-file function named project at the top keeps its settings in
// functions/project.toml, as before projects existed. That file is its
// settings, not a misplaced marker.
func TestTopLevelProjectPyKeepsItsSettingsFile(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/project.py":   fnBody,
		"functions/project.toml": "description = \"settings\"\n",
	})
	fns, _, err := DiscoverAll(cfg)
	if err != nil {
		t.Fatalf("an existing project.py with its settings file must keep working: %v", err)
	}
	fc, err := cfg.FunctionConfigFor(fns[0])
	if err != nil || fc.Description != "settings" {
		t.Fatalf("got %+v, %v", fc, err)
	}
}

// A project name is normalized as the console and the API normalize it, so the
// name deploy sends and the name check compares are the ones the API stores.
func TestProjectNameIsNormalizedAsTheAPIDoes(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"  Scrapers  ", "Scrapers"},
		{"Price \t\n scrapers", "Price scrapers"},
		{"\ufeffPrice\u00a0\u2003scrapers\u3000", "Price scrapers"},
		// U+0085 is whitespace to Go, not to JavaScript.
		{"a\u0085b", "a\u0085b"},
	} {
		if got := NormalizeProjectName(tc.raw); got != tc.want {
			t.Errorf("NormalizeProjectName(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	if !SameProject("Price scrapers", " price  SCRAPERS") || SameProject("Scrapers", "Scraper") {
		t.Fatal("SameProject should compare normalized names ignoring case")
	}

	fns, err := Discover(loadCfg(t, map[string]string{
		"functions/a/project.toml": "name = \"  Price   scrapers \"\n",
		"functions/a/f/main.py":    fnBody,
		"functions/b/project.toml": "name = \"" + strings.Repeat("😀", 40) + "\"\n",
		"functions/b/g/main.py":    fnBody,
	}))
	if err != nil {
		t.Fatalf("40 emoji are 80 UTF-16 code units, which the API accepts: %v", err)
	}
	if fns[0].Project.Name != "Price scrapers" {
		t.Fatalf("project name should be normalized, got %q", fns[0].Project.Name)
	}
}

// The folder decides a function's project, so a settings file that also sets
// one is refused with the file to fix, never silently ignored or obeyed.
func TestSettingsCannotSetAProject(t *testing.T) {
	cfg := loadCfg(t, map[string]string{
		"functions/a/project.toml":    "name = \"Scrapers\"\n",
		"functions/a/f/main.py":       fnBody,
		"functions/a/f/function.toml": "project = \"Other\"\n",
		"functions/g.py":              fnBody,
		"functions/g.toml":            "project = \"Other\"\n",
	})
	fns, err := Discover(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range fns {
		_, err := cfg.FunctionConfigFor(fn)
		if err == nil {
			t.Fatalf("%s: a settings file setting project must be refused", fn.ID())
		}
		want := "functions/g.toml sets project"
		if fn.Project != nil {
			want = "functions/a/f/function.toml sets project"
		}
		for _, w := range []string{want, "the folder it is in", ProjectMarker} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error should mention %q: %v", fn.ID(), w, err)
			}
		}
	}

	dir := write(t, map[string]string{
		"notte.toml":     "[project]\nname = \"demo\"\n\n[functions.g]\nproject = \"Other\"\n",
		"functions/g.py": fnBody,
	})
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "[functions.g] sets project") {
		t.Fatalf("a central block setting project must be refused by name, got %v", err)
	}
}
