package bundle

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealCorpus bundles every .py file in a real functions tree and checks
// that it survives: the bundler accepts it, the artifact compiles, and no
// top-level definition is lost. Any failure fails the test.
//
// Opt-in via NOTTE_CORPUS because it needs a checkout and takes a minute or
// two. It is the highest-value test here by some distance — a hand-written
// suite covers the cases its author thought of, while anything-api/marketplace
// is 2.5k files of production Python written by other people and by an agent,
// full of constructs nobody would think to write down. Point it at a
// marketplace checkout before trusting a change to the scanner:
//
//	cd bundle && NOTTE_CORPUS=~/path/to/anything-api/marketplace go test -run TestRealCorpus .
func TestRealCorpus(t *testing.T) {
	root := os.Getenv("NOTTE_CORPUS")
	if root == "" {
		t.Skip("set NOTTE_CORPUS")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 is needed to compile the artifacts: %v", err)
	}

	var files []string
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".py") {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("reading corpus %s: %v", root, err)
	}
	if len(files) == 0 {
		t.Fatalf("no .py files under %s", root)
	}
	t.Logf("found %d files", len(files))

	// Artifacts are written under out at their corpus path and compiled by
	// one Python process, which is much faster than one per file.
	out := t.TempDir()
	var artifacts []string
	var bundleErrs, lostDefs int
	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Bundle(os.DirFS(root), filepath.ToSlash(rel), Options{})
		if err != nil {
			bundleErrs++
			t.Errorf("bundle %s: %v", rel, err)
			continue
		}
		// Zero relative imports in this corpus, so every def must survive.
		orig, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("reading %s: %v", rel, err)
		}
		for _, line := range strings.Split(string(orig), "\n") {
			if strings.HasPrefix(line, "def ") && !strings.Contains(res.Code, line) {
				lostDefs++
				t.Errorf("lost def in %s: %q", rel, line)
				break
			}
		}
		artifact := filepath.Join(out, rel)
		if err := os.MkdirAll(filepath.Dir(artifact), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(artifact, []byte(res.Code), 0o644); err != nil {
			t.Fatal(err)
		}
		artifacts = append(artifacts, artifact)
	}

	// Prints one line to stdout per artifact that does not compile and exits
	// non-zero if there was any. compile() only parses; nothing in the corpus
	// runs. Warnings such as SyntaxWarning go to stderr and are not failures:
	// the code is valid Python.
	const compileAll = `import sys
bad = 0
for path in sys.stdin.read().splitlines():
    try:
        with open(path, "rb") as f:
            compile(f.read(), path, "exec")
    except Exception as e:
        bad += 1
        print(f"{path}: {type(e).__name__}: {e}")
sys.exit(1 if bad else 0)
`
	cmd := exec.Command(py, "-I", "-c", compileAll)
	cmd.Stdin = strings.NewReader(strings.Join(artifacts, "\n"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	compileOut, err := cmd.Output()
	compileErrs := 0
	for _, line := range strings.Split(strings.TrimSpace(string(compileOut)), "\n") {
		if line != "" {
			compileErrs++
			t.Errorf("compile %s", strings.TrimPrefix(line, out+string(filepath.Separator)))
		}
	}
	if err != nil && compileErrs == 0 {
		t.Errorf("compiling artifacts: %v\n%s", err, stderr.String())
	}

	t.Logf("RESULT files=%d bundleErrs=%d compileErrs=%d lostDefs=%d",
		len(files), bundleErrs, compileErrs, lostDefs)
}
