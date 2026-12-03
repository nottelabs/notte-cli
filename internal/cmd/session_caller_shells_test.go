//go:build linux || darwin

package cmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The option parser must agree with the shells themselves: each shape runs in
// every shell installed here, with a command string that prints __cmd__ and,
// for every word an option might take as its value, a script of that name
// that prints __script__. When a shell runs the command string, isRelay must
// say so; when it runs one of the words as a script, isRelay must not. The
// command string is written so that its text is not its output: an error
// message quoting it must not count as running it.
func TestIsRelay_MatchesInstalledShells(t *testing.T) {
	dir := t.TempDir()
	for _, word := range []string{"errexit", "nounset", "extglob", "nullglob", "sh"} {
		if err := os.WriteFile(filepath.Join(dir, word), []byte("echo __script__\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shapes := [][]string{
		{"-c"},
		{"-ec"},
		{"-ce"},
		{"-fc"},
		{"+c"},
		{"+ec"},
		{"-oc", "errexit"},
		{"-co", "errexit"},
		{"-eoc", "errexit"},
		{"+oc", "errexit"},
		{"-Oc", "extglob"},
		{"-ocO", "errexit", "extglob"},
		{"-ooc", "errexit", "nounset"},
		{"-oo", "errexit", "nounset", "-c"},
		{"-oerrexit", "-c"},
		{"-o", "errexit", "-c"},
		{"-o", "errexit", "+c"},
		{"+o", "errexit", "-c"},
		{"-O", "extglob", "-c"},
		{"+O", "nullglob", "-c"},
		{"--norc", "-c"},
		{"--rcfile", "/dev/null", "-c"},
		{"--rcfile", "/dev/null", "-oc", "errexit"},
		{"--emulate", "sh", "-c"},
		{"--emulate", "sh", "-oc", "errexit"},
		{"-e", "errexit"},
		{"-o", "errexit", "nounset"},
		{"-oo", "errexit", "nounset", "extglob"},
	}
	checked := 0
	for _, shell := range []string{"sh", "bash", "dash", "zsh", "ksh", "mksh", "tcsh", "csh", "fish"} {
		path, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		for _, shape := range shapes {
			args := append(append([]string{}, shape...), `echo __c""md__`)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			command := exec.CommandContext(ctx, path, args...)
			command.Dir = dir
			// No startup files: HOME and ZDOTDIR point at the empty directory.
			command.Env = []string{"HOME=" + dir, "ZDOTDIR=" + dir, "PATH=" + os.Getenv("PATH")}
			out, _ := command.CombinedOutput()
			cancel()
			ranCommand := strings.Contains(string(out), "__cmd__")
			ranScript := strings.Contains(string(out), "__script__")
			argv := append([]string{shell}, args...)
			got := isRelay(processInfo{name: shell, args: argv})
			if ranCommand && !got {
				t.Errorf("%s ran a command string, but isRelay(%q) is false", path, argv)
			}
			if ranScript && got {
				t.Errorf("%s ran a script, but isRelay(%q) is true", path, argv)
			}
			if ranCommand || ranScript {
				checked++
			}
		}
	}
	if checked == 0 {
		t.Skip("no shell ran any shape")
	}
	t.Logf("checked %d shell invocations", checked)
}
