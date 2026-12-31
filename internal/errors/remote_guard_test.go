//go:build !js

package errors_test

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const apiPackage = "github.com/nottelabs/notte-cli/internal/api"

type listedPackage struct {
	ImportPath string
	Dir        string
	Export     string
	GoFiles    []string
	Standard   bool
	DepOnly    bool
}

// A string an API response carries (an error, a message, a page's markdown)
// is someone else's text. Formatted into a plain error with fmt.Errorf or
// errors.New, it would reach an error report as is. It goes through Remote,
// whose report names only the kind of failure. This test type-checks every
// package of the CLI and fails on a call that formats such a field directly.
//
// It sees the field where the call reads it, not a copy in a variable first.
// A call whose value is known to be safe (a status the code just compared
// with fixed values, the CLI's own request) says so with a
// "//report:checked <why>" comment on its line.
func TestAPITextIsNeverFormattedIntoAPlainError(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("needs the go command")
	}
	root := moduleRoot(t)
	cmd := exec.Command("go", "list", "-export", "-deps", "-json", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS=", "GOARCH=", "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	exports := map[string]string{}
	var own []listedPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p listedPackage
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		exports[p.ImportPath] = p.Export
		if !p.Standard && !p.DepOnly && p.ImportPath != apiPackage {
			own = append(own, p)
		}
	}

	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})
	var violations []string
	for _, p := range own {
		var files []*ast.File
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		info := &types.Info{
			Types:      map[ast.Expr]types.TypeAndValue{},
			Uses:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
		}
		conf := types.Config{Importer: imp}
		if _, err := conf.Check(p.ImportPath, fset, files, info); err != nil {
			t.Fatalf("type-checking %s: %v", p.ImportPath, err)
		}
		for _, f := range files {
			checked := checkedLines(fset, f)
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || checked[fset.Position(call.Pos()).Line] {
					return true
				}
				args := formattedArgs(info, call)
				for _, arg := range args {
					if field := apiTextField(info, arg); field != "" {
						violations = append(violations, fset.Position(call.Pos()).String()+": "+field)
					}
				}
				return true
			})
		}
	}
	for _, v := range violations {
		rel := strings.TrimPrefix(v, root+string(filepath.Separator))
		t.Errorf("%s is formatted into a plain error; use apierrors.Remote so a report leaves it out", rel)
	}
}

// formattedArgs are the arguments fmt.Errorf or errors.New turns into the
// error's text.
func formattedArgs(info *types.Info, call *ast.CallExpr) []ast.Expr {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	fn, ok := info.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return nil
	}
	switch fn.Pkg().Path() + "." + fn.Name() {
	case "fmt.Errorf":
		if len(call.Args) > 1 {
			return call.Args[1:]
		}
	case "errors.New":
		return call.Args
	}
	return nil
}

// checkedLines are the lines with a "//report:checked" comment.
func checkedLines(fset *token.FileSet, f *ast.File) map[int]bool {
	lines := map[int]bool{}
	for _, group := range f.Comments {
		for _, c := range group.List {
			if strings.HasPrefix(c.Text, "//report:checked ") {
				lines[fset.Position(c.Pos()).Line] = true
			}
		}
	}
	return lines
}

// apiTextField names the first field of an API type the expression reads
// whose type is a plain string or bytes (named types such as status enums
// hold only the API's fixed values), or "" when there is none.
func apiTextField(info *types.Info, expr ast.Expr) string {
	found := ""
	ast.Inspect(expr, func(n ast.Node) bool {
		if found != "" {
			return false
		}
		// A call that makes an error (Remote, a typed error's constructor)
		// decides what a report sends for it.
		if call, ok := n.(*ast.CallExpr); ok && returnsError(info, call) {
			return false
		}
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		s := info.Selections[sel]
		if s == nil || s.Kind() != types.FieldVal {
			return true
		}
		recv := s.Recv()
		if p, ok := recv.(*types.Pointer); ok {
			recv = p.Elem()
		}
		named, ok := recv.(*types.Named)
		if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != apiPackage {
			return true
		}
		if isText(s.Obj().Type()) {
			found = "api." + named.Obj().Name() + "." + sel.Sel.Name
		}
		return true
	})
	return found
}

var errorType = types.Universe.Lookup("error").Type()

func returnsError(info *types.Info, call *ast.CallExpr) bool {
	t := info.TypeOf(call)
	return t != nil && types.Implements(t, errorType.Underlying().(*types.Interface))
}

func isText(t types.Type) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	switch t := t.(type) {
	case *types.Basic:
		return t.Kind() == types.String
	case *types.Slice:
		b, ok := t.Elem().(*types.Basic)
		return ok && b.Kind() == types.Byte
	}
	return false
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(strings.TrimSpace(string(out)))
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return root
}
