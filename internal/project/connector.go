package project

import (
	"fmt"
	"regexp"
	"strings"
)

// ConnectorConfig is one connector's settings: connector.toml beside its
// login.py, or an entry under [connectors.*] in notte.toml keyed by the
// directory name.
//
// It replaces managed-auth's connectors/<slug>.json. The two entrypoint paths
// from that format are absent, because the layout says where they are.
type ConnectorConfig struct {
	// Slug is the catalog slug, when it is not the directory name.
	//
	// The catalog only accepts lowercase letters, digits and single dashes
	// (opentable-restaurants), while a directory has to be an importable
	// package name for its relative imports to resolve, which rules dashes out
	// (opentable_restaurants). A slug is never derived from the directory by
	// rewriting underscores: a renamed folder would then silently become a new
	// catalog entry. So the directory name is the slug when it is a valid one,
	// and anything else is spelled out here.
	Slug string `toml:"slug"`

	Name            string   `toml:"name"`
	Domain          string   `toml:"domain"`
	Category        string   `toml:"category"`
	Color           string   `toml:"color"`
	Description     string   `toml:"description"`
	Method          string   `toml:"method"`
	LoginURL        string   `toml:"login_url"`
	AllowedDomains  []string `toml:"allowed_domains"`
	SupportsTOTP    bool     `toml:"supports_totp"`
	SupportsEmail   bool     `toml:"supports_email_2fa"`
	SupportsSMS     bool     `toml:"supports_sms_2fa"`
	ProxyCountry    string   `toml:"proxy_country"`
	RequiresHeadful bool     `toml:"requires_headful"`
	// UseStaticIP pins each connection to one of the purchased static exits
	// rather than a rotating residential one, for a site that punishes address
	// churn. The API applies it only to a proxied template, and every template
	// here is proxied: proxy_country defaults to "us".
	UseStaticIP bool `toml:"use_static_ip"`

	// Revision is the revision this connector was at before this stack first
	// deployed it: the "revision" of the connectors/<slug>.json it came from.
	//
	// Deploy derives revisions itself and records them in notte.lock.json, so
	// a connector written here never sets this. It exists for adoption. An
	// environment holding a revision newer than anything this checkout knows
	// was written from somewhere else, and deploy refuses to overwrite it;
	// this is how a connector that predates the stack says which revision it
	// already knows.
	Revision int `toml:"revision"`

	// Login and Verifier carry the per-role catalog copy. Neither names a
	// path: the entrypoints are login.py and verifier.py by definition.
	Login    RoleConfig `toml:"login"`
	Verifier RoleConfig `toml:"verifier"`

	// Source is the settings file this came from, relative to the project
	// root, when that is connector.toml rather than notte.toml.
	Source string `toml:"-"`
}

// RoleConfig is the catalog copy for one half of a connector.
type RoleConfig struct {
	Name        string `toml:"name"`
	Description string `toml:"description"`
}

// Template defaults, identical to managed-auth's TEMPLATE_DEFAULTS. The import
// writes every template field explicitly, so a field left unset has to be sent
// as the column's own default, or an import would quietly reset it.
const (
	DefaultConnectorMethod = "Managed login"
	DefaultProxyCountry    = "us"
)

var (
	colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	// slugRe is the API's own pattern for a template slug.
	slugRe    = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	countryRe = regexp.MustCompile(`^[a-z]{2}$`)
)

// SlugFor is the catalog slug of the connector in the directory dirName.
func (c ConnectorConfig) SlugFor(dirName string) string {
	if c.Slug != "" {
		return c.Slug
	}
	return dirName
}

// where names the place a connector's settings live, for error messages.
func (c ConnectorConfig) where(dirName string) string {
	if c.Source != "" {
		return c.Source
	}
	return fmt.Sprintf("[connectors.%s]", dirName)
}

// Validate checks everything the API constrains, so a bad value is caught by
// `notte stack check` rather than as a 422 in the middle of a deploy. The
// limits are ManagedAuthTemplateCreateRequest's and
// ManagedAuthTemplateBundleFunction's.
func (c ConnectorConfig) Validate(dirName string) []string {
	where := c.where(dirName)
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, where+" "+fmt.Sprintf(format, args...))
	}
	required := func(key, value string, max int) {
		switch {
		case value == "":
			add("needs %s", key)
		case len([]rune(value)) > max:
			add("%s is %d characters; the catalog allows %d", key, len([]rune(value)), max)
		}
	}
	optional := func(key, value string, max int) {
		if len([]rune(value)) > max {
			add("%s is %d characters; the catalog allows %d", key, len([]rune(value)), max)
		}
	}

	switch slug := c.SlugFor(dirName); {
	case c.Slug == "" && !slugRe.MatchString(dirName):
		add("needs slug: the directory name %q is not a catalog slug (lowercase letters, digits and single dashes), "+
			"and a directory cannot be renamed to one without breaking its imports. Set slug = %q",
			dirName, suggestSlug(dirName))
	case !slugRe.MatchString(slug):
		add("slug %q must be lowercase letters, digits and single dashes", slug)
	case len(slug) > 80:
		add("slug is %d characters; the catalog allows 80", len(slug))
	}

	required("name", c.Name, 120)
	required("domain", c.Domain, 255)
	required("category", c.Category, 80)
	if c.Color == "" {
		add("needs color")
	} else if !colorRe.MatchString(c.Color) {
		add("color %q must be #rrggbb", c.Color)
	}
	optional("description", c.Description, 500)
	optional("method", c.Method, 120)
	// The API checks the code against notte_sdk's country list; this only
	// catches a country name where a code belongs.
	if c.ProxyCountry != "" && !countryRe.MatchString(c.ProxyCountry) {
		add("proxy_country %q must be a lowercase two-letter country code", c.ProxyCountry)
	}
	if c.Revision < 0 {
		add("revision %d must not be negative", c.Revision)
	}
	for _, role := range []struct {
		key string
		cfg RoleConfig
	}{{"login", c.Login}, {"verifier", c.Verifier}} {
		required(role.key+".name", role.cfg.Name, 120)
		optional(role.key+".description", role.cfg.Description, 500)
	}
	return problems
}

// suggestSlug is a catalog slug close to a directory name, for an error
// message only. It is never applied: see Slug.
func suggestSlug(dirName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(dirName) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	parts := strings.FieldsFunc(b.String(), func(r rune) bool { return r == '-' })
	return strings.Join(parts, "-")
}

// Template is the bundle's template block: every field the import takes,
// with managed-auth's defaults for what is unset.
//
// Every field is always sent. An import overwrites the whole row, so leaving a
// field out would not mean "unchanged" — it would mean the server's default.
func (c ConnectorConfig) Template(dirName string) map[string]any {
	method := c.Method
	if method == "" {
		method = DefaultConnectorMethod
	}
	proxy := c.ProxyCountry
	if proxy == "" {
		proxy = DefaultProxyCountry
	}
	var loginURL any
	if c.LoginURL != "" {
		loginURL = c.LoginURL
	}
	allowed := make([]any, 0, len(c.AllowedDomains))
	for _, d := range c.AllowedDomains {
		allowed = append(allowed, d)
	}
	return map[string]any{
		"slug":               c.SlugFor(dirName),
		"name":               c.Name,
		"domain":             c.Domain,
		"category":           c.Category,
		"color":              c.Color,
		"description":        c.Description,
		"method":             method,
		"login_url":          loginURL,
		"allowed_domains":    allowed,
		"supports_totp":      c.SupportsTOTP,
		"supports_email_2fa": c.SupportsEmail,
		"supports_sms_2fa":   c.SupportsSMS,
		"proxy_country":      proxy,
		"requires_headful":   c.RequiresHeadful,
		"use_static_ip":      c.UseStaticIP,
	}
}

// CheckConnectorSlugs rejects two connectors that resolve to one catalog slug.
//
// Discovery already rejects two directories with one name; a slug key makes a
// second way to collide, and the catalog slug is unique across every
// workspace.
func CheckConnectorSlugs(connectors []Connector, configs map[string]ConnectorConfig) error {
	seen := map[string]string{}
	for _, c := range connectors {
		slug := configs[c.Dir].SlugFor(c.Name)
		if prev, dup := seen[slug]; dup {
			return fmt.Errorf("%s and %s are both the connector %q; a catalog slug is unique", prev, c.Dir, slug)
		}
		seen[slug] = c.Dir
	}
	return nil
}
