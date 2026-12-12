# Agent instructions

## Integration tests on every PR

- Every new command, and every change to what an existing command does, comes with an integration test in `tests/integration` that runs the real `notte` command against the API, as `profiles_sync_chrome_test.go` does for `profiles sync`. A unit test alone is not enough.
- Test with real inputs: data the real system produced (a browser's files, an API response, a user's config), not data our own code or a library we use wrote. A self-made fixture can miss formats the real system produces. Commit a fixture next to the script that generated it, with test data only, never data from a real account.
- A test for a bug must reproduce it: run it against the code before the fix and check that it fails with the reported error.
- Return the underlying error, not only a hint such as "retry". The hint must not hide the cause.
- Function projects: the API creates a project the first time a function names it, has no route to delete one, and returns no function's project. Tests use fixed project names so runs do not pile up projects, and check the `project` the CLI sent through a recording proxy (`stack_projects_test.go`).
- Before saying a feature works for users, run the command once the way a user would, on a real setup (for example a browser profile in daily use, not a fresh one). Report results without secret values.

## Tests

- Unit tests: `make test`. It also runs `bundle/`, which is its own Go module so the API server can import it, so a plain `go test ./...` from the root skips it; run `cd bundle && go test ./...` for that module.
- `go.work` joins `bundle/` to the CLI, so local builds and tests use the `bundle/` beside them. `go install …/cmd/notte@<version>` ignores `go.work` and uses the `github.com/nottelabs/notte-cli/bundle` version that the root `go.mod` requires. After a `bundle/` change the CLI needs, bump that requirement (`GOWORK=off go get github.com/nottelabs/notte-cli/bundle@<commit or bundle/vX.Y.Z tag>`), and check with `GOWORK=off go build ./cmd/notte`. Do not use a `replace` directive: `go install …@<version>` refuses a module whose `go.mod` has one.
- Bundler changes: also run `cd bundle && NOTTE_CORPUS=<anything-api checkout>/marketplace go test -run TestRealCorpus .`. It bundles and compiles about 2,600 real function files (needs `python3`) and fails on any bundle, compile or lost-definition error.
- Integration tests: `NOTTE_API_KEY=... NOTTE_API_URL=https://us-staging.notte.cc make test-integration`. CI runs them on every pull request into `main`.
- The `notte stack` connector test also needs `NOTTE_CATALOG_API_KEY`: the Managed Auth Connectors organization's key for the same environment. Only that organization can import a connector, even as a dry run; any other key gets a 403. CI reads it from the `MANAGED_AUTH_CATALOG_API_KEY_STAGING` secret.
- Connectors are checked against the SDK 1.10 runner (`/functions/health?sdk_generation=v110`, the API's `CONNECTOR_SDK_GENERATION`), not the default one functions use. No installable package carries that runner's upload policy, so `stack check` checks imports and the managed-auth contract locally, and the API applies the rest on `stack deploy --dry-run`.

## Evidence on every PR

- Before `gh pr ready`, run the `pr-evidence` skill (`.claude/skills/pr-evidence/SKILL.md`): the PR description gets an `## Evidence` section with a redacted transcript of the changed commands against a real API.
