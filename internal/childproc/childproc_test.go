package childproc

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestIsCredential(t *testing.T) {
	for _, name := range []string{
		"NOTTE_API_KEY",
		"NOTTE_API_KEY_FILE",
		"NOTTE_TAILNET_OAUTH_CLIENT_SECRET",
		"notte_api_key",
		"Notte_Api_Key",
		"NOTTE_SOME_TOKEN",
		"NOTTE_PROXY_PASSWORD",
		"AAC_TOKEN",
		"aac_token",
		"Aac_Token",
		"AAC_TOKEN_FILE",
		"AAC_PSK",
		"AAC_API_KEY",
	} {
		if !IsCredential(name) {
			t.Errorf("IsCredential(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"PATH",
		"HOME",
		"NOTTE_API_URL",
		"NOTTE_NO_UPDATE_CHECK",
		"NOTTE_INSTALL_DIR",
		"NOTTE_OUTPUT",
		"HTTPS_PROXY",
		"AAC_PROVIDER",
		"AAC_HOME",
		"",
		"=C:",
	} {
		if IsCredential(name) {
			t.Errorf("IsCredential(%q) = true, want false", name)
		}
	}
}

func TestEnvDropsCredentialsOnly(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"NOTTE_API_KEY=secret",
		"notte_api_key=secret",
		"NOTTE_API_KEY_FILE=/tmp/key",
		"NOTTE_TAILNET_OAUTH_CLIENT_SECRET=secret",
		"AAC_TOKEN=" + strings.Repeat("a", 64) + "_" + strings.Repeat("b", 64),
		"aac_token=secret",
		"NOTTE_API_URL=https://api.example",
		"=C:=C:\\work",
		"HOME=/home/u",
		"",
	}
	want := []string{
		"PATH=/usr/bin",
		"NOTTE_API_URL=https://api.example",
		"=C:=C:\\work",
		"HOME=/home/u",
		"",
	}
	if got := Env(in); !slices.Equal(got, want) {
		t.Errorf("Env() = %q, want %q", got, want)
	}
}

func TestCommandDropsCredentials(t *testing.T) {
	t.Setenv("NOTTE_API_KEY", "secret")
	t.Setenv("AAC_TOKEN", "secret")
	t.Setenv("NOTTE_API_URL", "https://api.example")
	cmd := Command(context.Background(), "true")
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "NOTTE_API_KEY=") || strings.HasPrefix(kv, "AAC_TOKEN=") {
			t.Fatalf("Command passed %q to the child", kv)
		}
	}
	if !slices.Contains(cmd.Env, "NOTTE_API_URL=https://api.example") {
		t.Errorf("Command dropped NOTTE_API_URL: %q", cmd.Env)
	}
}

// exemptDirs may start processes directly: this package, and test helpers
// that launch a browser for tests only.
var exemptDirs = []string{"internal/childproc", "internal/testutil"}

// TestNoDirectExec fails when shipped code starts a process without Command,
// so a new call site cannot hand the CLI's credentials to a child, and when
// code passes os.Environ() to one, which would bring them back.
func TestNoDirectExec(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var violations []string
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
			violations = append(violations, directExecCalls(t, path, rel)...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(violations) > 0 {
		t.Errorf("start processes with childproc.Command, which drops the CLI's credentials from the child's environment:\n%s",
			strings.Join(violations, "\n"))
	}
}

func directExecCalls(t *testing.T, path, rel string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}
	names := map[string]string{}
	for _, imp := range file.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		local := filepath.Base(p)
		if imp.Name != nil {
			local = imp.Name.Name
		}
		names[local] = p
	}
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		switch {
		case names[pkg.Name] == "os/exec" && (sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext"):
			found = append(found, fset.Position(sel.Pos()).String()+": exec."+sel.Sel.Name)
		case names[pkg.Name] == "os" && sel.Sel.Name == "Environ":
			found = append(found, fset.Position(sel.Pos()).String()+": os.Environ")
		case names[pkg.Name] == "syscall" && (sel.Sel.Name == "Exec" || sel.Sel.Name == "ForkExec" || sel.Sel.Name == "StartProcess"):
			found = append(found, fset.Position(sel.Pos()).String()+": syscall."+sel.Sel.Name)
		case names[pkg.Name] == "os" && sel.Sel.Name == "StartProcess":
			found = append(found, fset.Position(sel.Pos()).String()+": os.StartProcess")
		}
		return true
	})
	for i := range found {
		found[i] = strings.Replace(found[i], filepath.Dir(path), filepath.Dir(rel), 1)
	}
	return found
}
