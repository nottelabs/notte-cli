package pyenv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pythonVenv is a directory laid out like a venv around the system python3.
// A connector role is checked without the SDK, so no packages are needed.
func pythonVenv(t *testing.T) string {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	venv := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(PythonPath(venv)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(python, PythonPath(venv)); err != nil {
		t.Fatal(err)
	}
	return venv
}

func validateRole(t *testing.T, src, role string) *Verdict {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	v, err := ValidateConnectorRole(ctx, pythonVenv(t), loadFixture(t, "health_ok.json"), src, role)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

const goodLogin = `from pydantic import BaseModel


class LoginResult(BaseModel):
    success: bool


def run(session_id: str) -> LoginResult:
    return LoginResult(success=bool(session_id))
`

func TestConnectorRolePassesTheContract(t *testing.T) {
	v := validateRole(t, goodLogin, "login")
	if !v.OK {
		t.Fatalf("a contract-shaped login should pass: %v", v.Errors)
	}
	if len(v.Variables) != 1 || v.Variables[0].Name != "session_id" {
		t.Fatalf("variables = %+v", v.Variables)
	}
	// _-prefixed names are what every managed-auth connector uses, and what
	// the SDK 1.9 validator wrongly refuses for code that runs on 1.10.
	v = validateRole(t, "_PHRASES = ('a',)\n"+goodLogin, "login")
	if !v.OK {
		t.Fatalf("private names are fine on the connector runtime: %v", v.Errors)
	}
}

// The rules of managed-auth's check_contract and check_annotations.
func TestConnectorRoleContractViolations(t *testing.T) {
	cases := map[string]struct{ src, role, want string }{
		"extra parameter": {
			strings.Replace(goodLogin, "session_id: str)", "session_id: str, x: int = 1)", 1), "login",
			"must define run(session_id: str)",
		},
		// The API checks only the name; the caller always passes a string.
		"int session_id": {
			strings.Replace(goodLogin, "session_id: str)", "session_id: int)", 1), "login",
			"annotates session_id as int",
		},
		"unannotated session_id": {
			strings.Replace(goodLogin, "session_id: str)", "session_id)", 1), "login",
			"annotates session_id as nothing",
		},
		"wrong return":      {goodLogin, "verifier", "-> VerifierResult"},
		"no annotation":     {strings.Replace(goodLogin, " -> LoginResult", "", 1), "login", "found no return annotation"},
		"module-level call": {goodLogin + "\nrun('x')\n", "login", "calls run() at module level"},
		"bare Any": {
			strings.Replace(goodLogin, "from pydantic import BaseModel",
				"from typing import Any\nfrom pydantic import BaseModel\n\ndef h(x: Any) -> None:\n    pass\n", 1), "login",
			"annotates argument 'x' of h() as `Any`",
		},
		"quoted object":     {goodLogin + "\nv: \"object\" = 1\n", "login", "as `object`"},
		"disallowed import": {"import subprocess\n" + goodLogin, "login", "'subprocess' is not allowed"},
		"no run":            {"x = 1\n", "login", "does not define run()"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			v := validateRole(t, c.src, c.role)
			if v.OK || !strings.Contains(strings.Join(v.Errors, "\n"), c.want) {
				t.Fatalf("want an error containing %q, got ok=%v %v", c.want, v.OK, v.Errors)
			}
		})
	}
}

func TestNestedAnyIsAllowed(t *testing.T) {
	src := strings.Replace(goodLogin, "from pydantic import BaseModel",
		"from typing import Any\nfrom pydantic import BaseModel\n\npayload: dict[str, Any] = {}\n", 1)
	if v := validateRole(t, src, "login"); !v.OK {
		t.Fatalf("dict[str, Any] is the honest type of model_dump(): %v", v.Errors)
	}
}

func TestUnknownRoleIsRefused(t *testing.T) {
	if _, err := ValidateConnectorRole(context.Background(), t.TempDir(), loadFixture(t, "health_ok.json"), "", "logout"); err == nil {
		t.Fatal("only login and verifier are roles")
	}
}
