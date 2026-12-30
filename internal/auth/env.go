package auth

import (
	"net/url"
	"os"

	"github.com/nottelabs/notte-cli/internal/config"
)

// hostToEnvLabel maps known API hostnames to canonical environment labels.
//
// The EU API is part of production, not an environment of its own: the same
// console issues keys for both regions, and the region is in the key. Mapping
// it to "prod" keeps one saved key per environment, found whichever of the two
// hosts NOTTE_API_URL names, or neither.
var hostToEnvLabel = map[string]string{
	"api.notte.cc":         "prod",
	"eu-api.notte.cc":      "prod",
	"us-prod.notte.cc":     "prod",
	"us-staging.notte.cc":  "staging",
	"us-dev.notte.cc":      "dev",
	"us-dev-test.notte.cc": "dev",
}

// ResolveEnvLabel maps an API URL to a canonical environment label.
// Known hostnames are mapped to "prod", "staging", or "dev".
// Unknown hostnames use the hostname itself as the label.
// An empty URL defaults to "prod".
func ResolveEnvLabel(apiURL string) string {
	if apiURL == "" {
		return "prod"
	}
	u, err := url.Parse(apiURL)
	if err != nil || u.Host == "" {
		return "prod"
	}
	host := u.Hostname() // strips port
	if label, ok := hostToEnvLabel[host]; ok {
		return label
	}
	return host
}

// consoleByEnvLabel maps an environment to the console that issues its keys.
//
// Only environments whose console is known are listed. Guessing one would
// recreate the problem this exists to solve: an unlisted environment falls back
// to the default rather than to a plausible-looking hostname that may belong to
// something else.
var consoleByEnvLabel = map[string]string{
	"prod":    config.DefaultConsoleURL,
	"staging": "https://staging-console.notte.cc",
}

// ConsoleURL returns the console to sign in through.
//
// NOTTE_CONSOLE_URL wins when set. Otherwise the console is derived from the
// API being used, because the two have to agree: the console hands back one of
// its own API keys, and login stores it under the environment NOTTE_API_URL
// names. Defaulting to production regardless meant that pointing only
// NOTTE_API_URL at another environment sent the browser to the production
// console and filed a production key under that environment's name.
//
// An environment with no known console falls back to the default. That
// combination no longer passes silently: the key is validated against the
// configured API, which rejects a key issued by a different one.
func ConsoleURL() string {
	if u := os.Getenv(config.EnvConsoleURL); u != "" {
		return u
	}
	if u, ok := consoleByEnvLabel[ResolveEnvLabel(GetCurrentAPIURL())]; ok {
		return u
	}
	return config.DefaultConsoleURL
}

// KeyringKeyForEnv returns the env-qualified keyring key for the given label.
func KeyringKeyForEnv(envLabel string) string {
	return KeyringKey + ":" + envLabel
}

// GetCurrentAPIURL resolves the API URL before any credential is known:
// NOTTE_API_URL env var -> config file -> DefaultAPIURL.
//
// It names the environment keys are saved under and the API a login starts
// against. Requests made with a key go to APIURLForKey instead, which picks the
// key's region when no URL is set.
func GetCurrentAPIURL() string {
	return APIURLForKey("")
}

// APIURLForKey resolves the API URL to send apiKey to, using the same logic as
// GetClient(): NOTTE_API_URL env var -> config file -> the default API of the
// key's region (config.DefaultAPIURLFor). An unreadable config file counts as
// unset.
func APIURLForKey(apiKey string) string {
	u, err := ResolveAPIURL(apiKey)
	if err != nil {
		return config.DefaultAPIURLFor(apiKey)
	}
	return u
}

// RevocationURL is the API that can revoke key: the one its requests go to,
// except that a production key is revoked by its own region's API. Both
// production hosts share one saved key, so the key a login replaces can belong
// to another region than the configured production URL, and that region's API
// would refuse to revoke it.
func RevocationURL(key string) string {
	u := APIURLForKey(key)
	if isPublicProductionURL(u) {
		return config.DefaultAPIURLFor(key)
	}
	return u
}

// isPublicProductionURL is whether apiURL names one of Notte's public
// production hosts over HTTPS. Only the hostname table decides: an internal
// API whose host happens to be "prod" also gets the "prod" label, but its
// keys are its own.
func isPublicProductionURL(apiURL string) bool {
	u, err := url.Parse(apiURL)
	if err != nil || u.Scheme != "https" {
		return false
	}
	label, known := hostToEnvLabel[u.Hostname()]
	return known && label == "prod"
}

// ResolveAPIURL is APIURLForKey for making requests: an unreadable config
// file is an error rather than silently ignored.
func ResolveAPIURL(apiKey string) (string, error) {
	if u := os.Getenv(config.EnvAPIURL); u != "" {
		return u, nil
	}
	cfg, err := config.Load()
	if err != nil {
		return "", err
	}
	if cfg.HasAPIURL() {
		return cfg.APIURL, nil
	}
	return config.DefaultAPIURLFor(apiKey), nil
}
