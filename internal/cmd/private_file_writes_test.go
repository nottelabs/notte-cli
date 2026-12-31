package cmd

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Files the CLI writes from a session (downloads, screenshots, replays,
// network logs) show what the session displayed, so they are created readable
// by the user only (0600). This check fails when a new call sets a file's mode
// another way, so whether it holds session data is decided on purpose. It reads
// whole calls from the syntax tree, so formatting cannot hide one.

// Calls that set another mode, with the reason.
var notSessionDataMode = map[string]string{
	"cmd/files.go: os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())": "copies the mode of a temporary file os.CreateTemp made 0600",
	"cmd/files.go: tempFile.Chmod(fileMode)":                                                "the function source code download, not session data",
}

// fileModeCalls returns the calls in src that create a file or set its mode
// without passing 0o600 or 0o700.
func fileModeCalls(t *testing.T, fset *token.FileSet, src []byte) []string {
	t.Helper()
	parsed, err := parser.ParseFile(fset, "", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, isPkg := sel.X.(*ast.Ident)
		fromOS := isPkg && pkg.Name == "os"
		switch {
		case fromOS && (sel.Sel.Name == "WriteFile" || sel.Sel.Name == "OpenFile" || sel.Sel.Name == "Create" || sel.Sel.Name == "Chmod"):
		case !fromOS && sel.Sel.Name == "Chmod":
		default:
			return true
		}
		for _, arg := range call.Args {
			if lit, ok := arg.(*ast.BasicLit); ok && (lit.Value == "0o600" || lit.Value == "0o700") {
				return true
			}
		}
		var printed bytes.Buffer
		if err := printer.Fprint(&printed, fset, call); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, strings.Join(strings.Fields(printed.String()), " "))
		return true
	})
	return calls
}

func TestFilesAreCreatedPrivate(t *testing.T) {
	root := filepath.Join("..")
	fset := token.NewFileSet()
	var unexpected []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		for _, call := range fileModeCalls(t, fset, src) {
			key := filepath.ToSlash(relative) + ": " + call
			if _, ok := notSessionDataMode[key]; !ok {
				unexpected = append(unexpected, key)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(unexpected) > 0 {
		t.Fatalf("calls that set a file mode other than 0600, add the mode or a reason above:\n%s", strings.Join(unexpected, "\n"))
	}
}

func TestFileModeCallsSeesACallSplitAcrossLines(t *testing.T) {
	src := []byte("package p\nimport \"os\"\nfunc f() {\n\t_ = os.WriteFile(\n\t\t\"out\",\n\t\tnil,\n\t\t0o644,\n\t)\n\t// os.WriteFile(\"commented\", nil, 0o644)\n}\n")
	got := fileModeCalls(t, token.NewFileSet(), src)
	if len(got) != 1 || got[0] != `os.WriteFile( "out", nil, 0o644, )` {
		t.Fatalf("calls = %q", got)
	}
}
