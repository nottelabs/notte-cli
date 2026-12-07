# Agent instructions

## Browser data and profile sync

Changes to `profiles sync`, or to anything under `internal/browser` that reads a browser's files on disk (cookies, localStorage, IndexedDB, OPFS, profile lists), follow these rules on every PR:

- Add or extend an integration test in `tests/integration` that runs the real `notte profiles sync` command against the API, as `profiles_sync_chrome_test.go` does. A unit test alone is not enough.
- Test against files the browser itself wrote, not files our own code or goleveldb wrote. Our writers never produce some of the browser's on-disk shapes: Chrome reuses its LevelDB log across restarts, and goleveldb rejects the log entries that creates. Fixtures live in `internal/browser/testdata/<browser>/`, next to the script that generated them, and hold test origins only, never data from a real profile.
- A fixture for a bug must reproduce it: run the test against the code before the fix and check that it fails with the reported error.
- Return the underlying error, not only a hint such as "close the browser and retry". The hint must not hide the cause.
- Before saying a sync feature works, run `notte profiles sync` once against a browser profile in daily use, not a fresh one. Report the result without values: counts, origins and errors only.

## Tests

- Unit tests: `make test`.
- Integration tests: `NOTTE_API_KEY=... NOTTE_API_URL=https://us-staging.notte.cc make test-integration`. CI runs them on every pull request.
