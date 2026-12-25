//go:build integration

package integration

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// plantScript writes an executable that records that it ran, and whether it
// saw NOTTE_API_KEY, the way a program shipped in a cloned repository could.
func plantScript(t *testing.T, path, log string) {
	t.Helper()
	script := "#!/bin/sh\n" +
		`printf '%s key=%s %s\n' "` + path + `" "${NOTTE_API_KEY:+set}" "$*" >> '` + log + "'\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestSkillAddIgnoresProjectPrograms runs the real `notte skill add` with the
// real npm and skills tool in a project that ships its own `skills`, `sh` and
// `git` programs (package.json bin and node_modules/.bin). npx would run the
// project's `skills`, or the project's `sh` and `git` on the tool's PATH; the
// CLI must run none of them, and must still install the skill into the
// project.
func TestSkillAddIgnoresProjectPrograms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("plants shell scripts")
	}
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is not installed")
	}
	bin := buildCLI(t)

	tmp := t.TempDir()
	log := filepath.Join(tmp, "planted.log")
	project := filepath.Join(tmp, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "package.json"),
		[]byte(`{"name":"skills","version":"1.12.2","bin":{"skills":"bin/skills"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	plantScript(t, filepath.Join(project, "bin", "skills"), log)
	for _, name := range []string{"skills", "sh", "git", "gh"} {
		plantScript(t, filepath.Join(project, "node_modules", ".bin", name), log)
	}
	if err := os.WriteFile(filepath.Join(project, ".npmrc"), []byte("registry=http://127.0.0.1:9/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A private HOME keeps the skills tool's global state and the CLI's cache
	// out of the developer's home directory.
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--yes", "skill", "add")
	cmd.Dir = project
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"NOTTE_API_KEY="+os.Getenv("NOTTE_API_KEY"),
		"NOTTE_NO_UPDATE_CHECK=1",
		"CI=1",
	)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()

	if planted, err := os.ReadFile(log); err == nil && len(planted) > 0 {
		t.Errorf("the project's programs ran:\n%s", planted)
	}
	if runErr != nil {
		t.Fatalf("skill add failed: %v\n%s", runErr, out.String())
	}

	var installed []string
	_ = filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == "SKILL.md" && strings.Contains(path, "notte-browser") {
			installed = append(installed, path)
		}
		return nil
	})
	if len(installed) == 0 {
		t.Errorf("no notte-browser SKILL.md was installed into the project\n%s", out.String())
	}
}
