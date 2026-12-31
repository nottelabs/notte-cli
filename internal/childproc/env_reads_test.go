package childproc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// notCredentials are the environment variables the CLI reads that hold no
// secret, so its children keep them. Every other variable the CLI reads must
// be a credential by IsCredential, which Command drops.
var notCredentials = []string{
	// The CLI's settings.
	"NOTTE_API_URL",
	"NOTTE_CONFIG_DIR",
	"NOTTE_CONSOLE_URL",
	"NOTTE_FORCE_INTERACTIVE",
	"NOTTE_FUNCTION_ID",
	"NOTTE_NO_UPDATE_CHECK",
	"NOTTE_OUTPUT",
	"NOTTE_REQUEST_ORIGIN",
	"NOTTE_SESSION_ID",
	"NOTTE_TELEMETRY",
	// Terminal, desktop and opt-out conventions.
	"DO_NOT_TRACK",
	"FORCE_HYPERLINK",
	"KITTY_WINDOW_ID",
	"NO_COLOR",
	"TERM",
	"TERM_PROGRAM",
	"VTE_VERSION",
	"WT_SESSION",
	"XDG_CONFIG_HOME",
}

// TestEnvReadsAreClassified fails when the CLI reads an environment variable
// that is neither a credential by IsCredential nor listed in notCredentials,
// so a credential the CLI starts reading under a new name cannot reach its
// children unnoticed.
func TestEnvReadsAreClassified(t *testing.T) {
	for _, name := range notCredentials {
		if IsCredential(name) {
			t.Errorf("%s is listed as not a credential, but IsCredential drops it", name)
		}
	}

	reads, unresolved := envReads(t)
	if len(reads) == 0 {
		t.Fatal("found no environment reads; the scan is broken")
	}
	for _, problem := range unresolved {
		t.Errorf("cannot tell which environment variable this reads (use a string constant): %s", problem)
	}
	names := make([]string, 0, len(reads))
	for name := range reads {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if IsCredential(name) || slices.Contains(notCredentials, name) {
			continue
		}
		t.Errorf("%s reads %s: if it holds a secret, make IsCredential drop it from children; otherwise add it to notCredentials",
			reads[name], name)
	}
}

// TestEnvReadsSeesKnownCredentials keeps the scan honest: it must find the
// credentials the CLI is known to read.
func TestEnvReadsSeesKnownCredentials(t *testing.T) {
	reads, _ := envReads(t)
	for _, name := range []string{"NOTTE_API_KEY", "NOTTE_API_KEY_FILE", "NOTTE_TAILNET_OAUTH_CLIENT_SECRET", "AAC_TOKEN"} {
		if _, ok := reads[name]; !ok {
			t.Errorf("the scan did not find the read of %s", name)
		}
		if !IsCredential(name) {
			t.Errorf("IsCredential(%q) = false", name)
		}
	}
}

// envReads returns every environment variable read by the CLI's code outside
// exemptDirs, with one position for each, and the reads whose name it cannot
// resolve. A read is a call of os.Getenv, os.LookupEnv or syscall.Getenv, or
// of a function parameter named getenv (helpers take os.Getenv so tests can
// replace it). Names are string literals or string constants of any package.
func envReads(t *testing.T) (map[string]string, []string) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	type parsed struct {
		file *ast.File
		rel  string
	}
	var files []parsed
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if slices.Contains(exemptDirs, rel) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse %s: %v", rel, err)
			}
			files = append(files, parsed{file, rel})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	consts := map[string]string{}
	for _, f := range files {
		for _, decl := range f.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if value, err := strconv.Unquote(lit.Value); err == nil {
							consts[name.Name] = value
						}
					}
				}
			}
		}
	}

	resolve := func(expr ast.Expr) (string, bool) {
		switch e := expr.(type) {
		case *ast.BasicLit:
			if e.Kind == token.STRING {
				value, err := strconv.Unquote(e.Value)
				return value, err == nil
			}
		case *ast.Ident:
			value, ok := consts[e.Name]
			return value, ok
		case *ast.SelectorExpr:
			value, ok := consts[e.Sel.Name]
			return value, ok
		}
		return "", false
	}

	reads := map[string]string{}
	var unresolved []string
	for _, f := range files {
		imports := map[string]string{}
		for _, imp := range f.file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			local := filepath.Base(p)
			if imp.Name != nil {
				local = imp.Name.Name
			}
			imports[local] = p
		}
		ast.Inspect(f.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			isRead := false
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := fun.X.(*ast.Ident); ok {
					switch imports[pkg.Name] {
					case "os":
						isRead = fun.Sel.Name == "Getenv" || fun.Sel.Name == "LookupEnv"
					case "syscall":
						isRead = fun.Sel.Name == "Getenv"
					}
				}
			case *ast.Ident:
				isRead = fun.Name == "getenv"
			}
			if !isRead {
				return true
			}
			pos := fset.Position(call.Pos())
			where := f.rel + ":" + strconv.Itoa(pos.Line)
			name, ok := resolve(call.Args[0])
			if !ok {
				unresolved = append(unresolved, where)
				return true
			}
			if _, seen := reads[name]; !seen {
				reads[name] = where
			}
			return true
		})
	}
	return reads, unresolved
}
