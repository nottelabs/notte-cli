package project

import (
	"strings"
	"testing"
)

func discoverAll(t *testing.T, files map[string]string) ([]Function, []Connector, error) {
	t.Helper()
	if _, ok := files["notte.toml"]; !ok {
		files["notte.toml"] = "[project]\nname = \"demo\"\n"
	}
	dir := write(t, files)
	cfg, err := Load(dir)
	if err != nil {
		return nil, nil, err
	}
	return DiscoverAll(cfg)
}

// A directory with login.py and verifier.py is a connector. The filename
// declares the kind, so the two roles sit beside each other without needing a
// second reserved directory name.
func TestConnectorIsADirectoryWithBothRoles(t *testing.T) {
	fns, conns, err := discoverAll(t, map[string]string{
		"functions/bluesky/login.py":    "def run(session_id: str):\n    return 1\n",
		"functions/bluesky/verifier.py": "def run(session_id: str):\n    return 1\n",
		"functions/bluesky/helpers.py":  "def h():\n    return 1\n",
		"functions/scraper/main.py":     "def run():\n    return 1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fns) != 1 || fns[0].Name != "scraper" {
		t.Fatalf("functions = %+v", fns)
	}
	if len(conns) != 1 || conns[0].Name != "bluesky" {
		t.Fatalf("connectors = %+v", conns)
	}
	if conns[0].Login != "bluesky/login.py" || conns[0].Verifier != "bluesky/verifier.py" {
		t.Fatalf("entrypoints = %q %q", conns[0].Login, conns[0].Verifier)
	}
}

// Half a connector is an unfinished connector, not a folder. Treating it as a
// grouping directory would deploy neither role and say nothing.
func TestHalfAConnectorIsAnError(t *testing.T) {
	for _, missing := range []struct{ have, want string }{
		{"login.py", "verifier.py"},
		{"verifier.py", "login.py"},
	} {
		_, _, err := discoverAll(t, map[string]string{
			"functions/bluesky/" + missing.have: "def run(session_id: str):\n    return 1\n",
		})
		if err == nil {
			t.Fatalf("%s alone should be an error", missing.have)
		}
		if !strings.Contains(err.Error(), missing.want) {
			t.Errorf("error should name the missing half %q: %v", missing.want, err)
		}
	}
}

// Grouping is a convention, not a rule: both depths work, so a project can
// stay flat while small and group when it is not.
func TestDiscoveryIsDepthIndependent(t *testing.T) {
	fns, conns, err := discoverAll(t, map[string]string{
		"functions/flat/main.py":             "def run():\n    return 1\n",
		"functions/group/nested/main.py":     "def run():\n    return 1\n",
		"functions/auth/bluesky/login.py":    "def run(session_id: str):\n    return 1\n",
		"functions/auth/bluesky/verifier.py": "def run(session_id: str):\n    return 1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, f := range fns {
		names[f.Name] = f.Entrypoint
	}
	if names["flat"] != "flat/main.py" || names["nested"] != "group/nested/main.py" {
		t.Fatalf("functions = %+v", fns)
	}
	// The slug is the directory name, never the path: a grouping directory
	// must not leak into a globally unique catalog slug.
	if len(conns) != 1 || conns[0].Name != "bluesky" {
		t.Fatalf("connector name should be the directory, not the path: %+v", conns)
	}
	if conns[0].Login != "auth/bluesky/login.py" {
		t.Fatalf("entrypoint = %q", conns[0].Login)
	}
}

// A unit's subdirectories are its own helpers, not more units.
func TestAUnitIsNotSearchedFurther(t *testing.T) {
	fns, _, err := discoverAll(t, map[string]string{
		"functions/outer/main.py":       "def run():\n    return 1\n",
		"functions/outer/inner/main.py": "def run():\n    return 1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fns) != 1 || fns[0].Name != "outer" {
		t.Fatalf("a nested main.py inside a function is a helper, not a unit: %+v", fns)
	}
}

// Grouping makes this reachable, and for connectors the name is a catalog slug
// unique across every workspace.
func TestTwoUnitsCannotClaimOneName(t *testing.T) {
	_, _, err := discoverAll(t, map[string]string{
		"functions/a/report/main.py": "def run():\n    return 1\n",
		"functions/b/report/main.py": "def run():\n    return 1\n",
	})
	if err == nil {
		t.Fatal("two functions deploying as the same name must be an error")
	}
	if !strings.Contains(err.Error(), "report") {
		t.Errorf("error should name the collision: %v", err)
	}
}

func TestDirectoryWithBothKindsIsAnError(t *testing.T) {
	_, _, err := discoverAll(t, map[string]string{
		"functions/confused/main.py":  "def run():\n    return 1\n",
		"functions/confused/login.py": "def run(session_id: str):\n    return 1\n",
	})
	if err == nil || !strings.Contains(err.Error(), "one or the other") {
		t.Fatalf("got %v", err)
	}
}

func TestUnknownConnectorConfigIsRejected(t *testing.T) {
	_, _, err := discoverAll(t, map[string]string{
		"notte.toml":                    "[project]\nname=\"d\"\n\n[connectors.typo]\nname = \"Typo\"\ndomain = \"x.test\"\n",
		"functions/bluesky/login.py":    "def run(session_id: str):\n    return 1\n",
		"functions/bluesky/verifier.py": "def run(session_id: str):\n    return 1\n",
	})
	if err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("a [connectors.x] block with no connector x should be rejected: %v", err)
	}
}

func validConnector() ConnectorConfig {
	return ConnectorConfig{
		Name: "Bluesky", Domain: "bsky.app", Category: "Social", Color: "#0085ff", ProxyCountry: "us",
		Login:    RoleConfig{Name: "Bluesky managed login"},
		Verifier: RoleConfig{Name: "Bluesky login verifier"},
	}
}

func TestConnectorConfigValidation(t *testing.T) {
	ok := validConnector()
	if p := ok.Validate("bluesky"); len(p) != 0 {
		t.Fatalf("valid config reported %v", p)
	}
	bad := ConnectorConfig{Color: "0085ff", ProxyCountry: "usa"}
	p := bad.Validate("bluesky")
	for _, want := range []string{"needs name", "needs domain", "needs category", "color", "proxy_country", "login.name", "verifier.name"} {
		if !strings.Contains(strings.Join(p, "\n"), want) {
			t.Errorf("expected a problem mentioning %q, got %v", want, p)
		}
	}
}

// The catalog's own limits, so a long description is a check failure rather
// than a 422 halfway through a deploy.
func TestConnectorConfigEnforcesTheCatalogLimits(t *testing.T) {
	c := validConnector()
	c.Description = strings.Repeat("x", 501)
	c.Login.Name = strings.Repeat("y", 121)
	c.Revision = -1
	p := strings.Join(c.Validate("bluesky"), "\n")
	for _, want := range []string{"description is 501 characters", "login.name is 121 characters", "revision -1"} {
		if !strings.Contains(p, want) {
			t.Errorf("expected %q in %s", want, p)
		}
	}
}

// A directory has to be an importable package, a catalog slug cannot have an
// underscore: opentable_restaurants/ deploys as opentable-restaurants only by
// saying so, never by a silent rewrite that a folder rename would change.
func TestSlugIsTheDirectoryNameOrSpelledOut(t *testing.T) {
	c := validConnector()
	if got := c.SlugFor("bluesky"); got != "bluesky" {
		t.Fatalf("slug = %q", got)
	}
	p := strings.Join(c.Validate("opentable_restaurants"), "\n")
	if !strings.Contains(p, `slug = "opentable-restaurants"`) {
		t.Fatalf("an underscored directory should be told the slug to set: %s", p)
	}
	c.Slug = "opentable-restaurants"
	if p := c.Validate("opentable_restaurants"); len(p) != 0 {
		t.Fatalf("an explicit slug should satisfy it: %v", p)
	}
	if got := c.Template("opentable_restaurants")["slug"]; got != "opentable-restaurants" {
		t.Fatalf("template slug = %v", got)
	}
	// A hyphenated directory is already a slug.
	if p := validConnector().Validate("shop-apotheke"); len(p) != 0 {
		t.Fatalf("a hyphenated directory needs no slug key: %v", p)
	}
	c.Slug = "Bad_Slug"
	if p := c.Validate("x"); len(p) != 1 {
		t.Fatalf("an invalid explicit slug should be refused: %v", p)
	}
}

// Every template field is sent, with managed-auth's defaults for what is
// unset, because an import overwrites the whole row.
func TestTemplateSendsEveryFieldWithManagedAuthDefaults(t *testing.T) {
	tmpl := ConnectorConfig{Name: "N", Domain: "d.test", Category: "C", Color: "#000000"}.Template("n")
	want := map[string]any{
		"slug": "n", "description": "", "method": "Managed login", "login_url": nil,
		"supports_totp": false, "supports_email_2fa": false, "supports_sms_2fa": false,
		"proxy_country": "us", "requires_headful": false, "use_static_ip": false,
	}
	for k, v := range want {
		if tmpl[k] != v {
			t.Errorf("%s = %#v, want %#v", k, tmpl[k], v)
		}
	}
	if d, ok := tmpl["allowed_domains"].([]any); !ok || len(d) != 0 {
		t.Errorf("allowed_domains = %#v, want an empty list", tmpl["allowed_domains"])
	}
	if len(tmpl) != 15 {
		t.Errorf("template has %d fields; managed-auth's TEMPLATE_FIELDS has 15", len(tmpl))
	}
	on := ConnectorConfig{UseStaticIP: true}.Template("n")
	if on["use_static_ip"] != true {
		t.Error("use_static_ip should be sent")
	}
}

func TestTwoConnectorsCannotClaimOneSlug(t *testing.T) {
	conns := []Connector{{Name: "a", Dir: "a"}, {Name: "b", Dir: "b"}}
	configs := map[string]ConnectorConfig{"b": {Slug: "a"}}
	if err := CheckConnectorSlugs(conns, configs); err == nil {
		t.Fatal("b's slug key claims a's slug")
	}
}

func TestSelectUnitsMatchesEitherKind(t *testing.T) {
	fns, conns, err := discoverAll(t, map[string]string{
		"functions/auth/bluesky/login.py":    "def run(session_id: str):\n    return 1\n",
		"functions/auth/bluesky/verifier.py": "def run(session_id: str):\n    return 1\n",
		"functions/report/main.py":           "def run():\n    return 1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string][2]int{
		"":                                {1, 1},
		"bluesky":                         {0, 1},
		"blue*":                           {0, 1},
		"auth/bluesky":                    {0, 1},
		"functions/auth/bluesky/login.py": {0, 1},
		"report":                          {1, 0},
	} {
		f, c, err := SelectUnits(fns, conns, target, "functions")
		if err != nil {
			t.Fatalf("%q: %v", target, err)
		}
		if len(f) != want[0] || len(c) != want[1] {
			t.Errorf("%q selected %d function(s) and %d connector(s), want %v", target, len(f), len(c), want)
		}
	}
	if _, _, err := SelectUnits(fns, conns, "nothing", "functions"); err == nil || !strings.Contains(err.Error(), "bluesky (connector)") {
		t.Fatalf("a target matching nothing should list both kinds: %v", err)
	}
}

// A bare .py is a single-file function only at the top level. Deeper down it
// belongs to whatever contains it, or an unfinished directory looks populated
// and its helpers get deployed.
func TestBarePythonIsAFunctionOnlyAtTheTopLevel(t *testing.T) {
	fns, _, err := discoverAll(t, map[string]string{
		"functions/quick.py":           "def run():\n    return 1\n",
		"functions/group/deep/main.py": "def run():\n    return 1\n",
		"functions/group/helper.py":    "def h():\n    return 1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range fns {
		got[f.Name] = true
	}
	if !got["quick"] {
		t.Error("a top-level .py should be a function")
	}
	if got["helper"] {
		t.Error("a .py inside a grouping directory is a helper, not a function")
	}
	if !got["deep"] {
		t.Error("the nested directory function should still be found")
	}
}
