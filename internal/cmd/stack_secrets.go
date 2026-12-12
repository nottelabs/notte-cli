package cmd

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/project"
)

var stackSecretsCmd = &cobra.Command{
	Use:   "secrets",
	Short: "Compare the secrets your functions need against what is configured",
}

var stackSecretsDiffCmd = &cobra.Command{
	Use:   "diff",
	Short: "Report required secrets that are not configured",
	Long: `List every secret this stack's deployed functions declare and show which
are missing from this environment.

Only the functions notte.lock.json records for the environment are compared.
Other functions in the account are not this stack's, so a secret one of them
lacks never fails the diff.

What a function requires is computed server-side at upload, by scanning for
os.environ reads plus any NOTTE_REQUIRED_SECRETS constant — so this reflects
what the API will preflight, not a local guess.`,
	Args: cobra.NoArgs,
	RunE: runStackSecretsDiff,
}

var stackSecretsPushCmd = &cobra.Command{
	Use:   "push [file]",
	Short: "Set missing secrets from a .env file",
	Long: `Read KEY=VALUE lines and set the ones this environment is missing.

Defaults to .env.<env>, which the scaffolded .gitignore already excludes.
Existing secrets are never touched: the API has no update, so changing one
means delete-then-create, and doing that implicitly would leave a window where
a live function has no secret at all.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runStackSecretsPush,
}

func init() {
	stackCmd.AddCommand(stackSecretsCmd)
	stackSecretsCmd.AddCommand(stackSecretsDiffCmd)
	stackSecretsCmd.AddCommand(stackSecretsPushCmd)
}

// stackScope is the part of the account secrets diff looks at: the functions
// this stack deployed to one environment.
type stackScope struct {
	// deployed maps each function id the lockfile records for the environment
	// to the stack's name for that function.
	deployed map[string]string
	// notDeployed are discovered functions with no id in the environment.
	// What a function requires is computed at upload, so it is not known yet.
	notDeployed []string
}

func loadStackScope(cfg *project.Config, env string) (*stackScope, error) {
	lock, err := project.LoadLock(cfg.Root)
	if err != nil {
		return nil, err
	}
	functions, err := project.Discover(cfg)
	if err != nil {
		return nil, err
	}
	scope := &stackScope{deployed: map[string]string{}}
	for _, fn := range functions {
		state, ok := lock.State(fn.Entrypoint, env)
		if !ok || state.FunctionID == "" {
			scope.notDeployed = append(scope.notDeployed, fn.ID())
			continue
		}
		scope.deployed[state.FunctionID] = fn.ID()
	}
	sort.Strings(scope.notDeployed)
	return scope, nil
}

// requiredSecrets maps each secret the stack's deployed functions declare to
// the functions that declare it.
//
// Every other function in the listing is skipped. On a shared account those
// belong to someone else, and a secret one of them lacks is not this stack's
// to set, so counting it made diff fail for every user of the account.
// notFound names functions the lockfile records but the listing lacks.
func requiredSecrets(functions []api.FunctionListItemResponse, deployed map[string]string) (map[string][]string, []string) {
	byName := map[string][]string{}
	listed := map[string]bool{}
	for _, fn := range functions {
		name, ours := deployed[fn.FunctionId]
		if !ours {
			continue
		}
		listed[fn.FunctionId] = true
		if fn.RequiredSecrets == nil {
			continue
		}
		for _, secret := range *fn.RequiredSecrets {
			byName[secret] = append(byName[secret], name)
		}
	}
	for secret := range byName {
		sort.Strings(byName[secret])
	}
	var notFound []string
	for id, name := range deployed {
		if !listed[id] {
			notFound = append(notFound, name)
		}
	}
	sort.Strings(notFound)
	return byName, notFound
}

func runStackSecretsDiff(cmd *cobra.Command, args []string) error {
	cfg, err := loadStack()
	if err != nil {
		return err
	}
	dest, err := resolveStackTarget(cfg)
	if err != nil {
		return err
	}
	scope, err := loadStackScope(cfg, dest.Env)
	if err != nil {
		return err
	}
	client := dest.client
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	functions, err := listAllFunctions(ctx, client)
	if err != nil {
		return err
	}
	required, notFound := requiredSecrets(functions, scope.deployed)
	configured, err := configuredSecretNames(ctx, client)
	if err != nil {
		return err
	}

	var missing, satisfied []string
	for secret := range required {
		if configured[secret] {
			satisfied = append(satisfied, secret)
		} else {
			missing = append(missing, secret)
		}
	}
	// Configured but required by no function in this stack. Reported, never
	// deleted: a secret may exist for a function that has not been deployed
	// yet, or for another stack on the same account.
	var extra []string
	for name := range configured {
		if _, needed := required[name]; !needed {
			extra = append(extra, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(satisfied)
	sort.Strings(extra)

	if IsJSONOutput() {
		return GetFormatter().Print(map[string]any{
			"env": dest.Env, "missing": missing, "satisfied": satisfied, "unused": extra,
			"not_deployed": scope.notDeployed, "not_found": notFound,
		})
	}
	for _, s := range missing {
		PrintInfo(fmt.Sprintf("  ✗ %-28s required by %s", s, strings.Join(required[s], ", ")))
	}
	for _, s := range satisfied {
		PrintInfo(fmt.Sprintf("  ✓ %-28s required by %s", s, strings.Join(required[s], ", ")))
	}
	for _, s := range extra {
		PrintInfo(fmt.Sprintf("  · %-28s set but required by no function in this stack", s))
	}
	for _, name := range scope.notDeployed {
		PrintInfo(fmt.Sprintf("  + %-28s not deployed to %s, so its secrets are not known yet", name, dest.Env))
	}
	for _, name := range notFound {
		PrintInfo(fmt.Sprintf("  ? %-28s in %s but not found in %s", name, project.LockName, dest.Env))
	}
	if len(missing)+len(satisfied)+len(extra)+len(scope.notDeployed)+len(notFound) == 0 {
		PrintInfo("no function in this stack declares a secret, and none are configured")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%d required secret(s) are not configured", len(missing))
	}
	return nil
}

var envLine = regexp.MustCompile(`^\s*(?:export\s+)?([A-Z_][A-Z0-9_]*)\s*=\s*(.*)$`)

func runStackSecretsPush(cmd *cobra.Command, args []string) error {
	cfg, err := loadStack()
	if err != nil {
		return err
	}
	dest, err := resolveStackTarget(cfg)
	if err != nil {
		return err
	}
	client := dest.client

	// Defaults to the file named for the environment being written to, so
	// pushing to staging cannot pick up prod's values.
	path := filepath.Join(cfg.Root, ".env."+dest.Env)
	if len(args) == 1 {
		path = args[0]
	}
	values, err := readEnvFile(path)
	if err != nil {
		return err
	}
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	configured, err := configuredSecretNames(ctx, client)
	if err != nil {
		return err
	}

	var created, skipped []string
	for _, name := range sortedNames(values) {
		if configured[name] {
			skipped = append(skipped, name)
			continue
		}
		body := api.StoreSecretJSONRequestBody{
			Name: name, Namespace: api.FunctionEnv, Value: values[name],
		}
		resp, err := client.Client().StoreSecretWithResponse(ctx, &api.StoreSecretParams{}, body)
		if err != nil {
			return fmt.Errorf("set %s: %w", name, err)
		}
		if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
			return fmt.Errorf("set %s: %w", name, err)
		}
		created = append(created, name)
	}

	for _, name := range created {
		PrintInfo("  set      " + name)
	}
	for _, name := range skipped {
		PrintInfo("  exists   " + name + " (delete it first to change the value)")
	}
	return PrintResult(
		fmt.Sprintf("\n%d set, %d already configured", len(created), len(skipped)),
		map[string]any{"created": created, "skipped": skipped, "source": path},
	)
}

// readEnvFile parses KEY=VALUE lines. Values are never echoed anywhere.
func readEnvFile(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w\n  create it, or pass a path", filepath.Base(path), err)
	}
	defer func() { _ = file.Close() }()

	out := map[string]string{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := envLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		value := strings.TrimSpace(m[2])
		value = strings.Trim(value, `"'`)
		out[m[1]] = value
	}
	return out, scanner.Err()
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
