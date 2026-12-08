---
name: pr-evidence
description: Add an Evidence section to a notte-cli pull request before it is marked ready - a redacted terminal transcript of the changed commands run against a real Notte API, old and new output for changed behavior, or a status line saying why it could not be shown yet. Use before `gh pr ready` on any PR in this repository, and when asked to add evidence to a PR.
---

# PR evidence

A reviewer should see the change working without checking out the branch.
Before marking a PR ready, add an `## Evidence` section to its description.
This repository is public, so write everything for outside readers.

## What to show

- **A changed or new command:** a terminal transcript of the command run the
  way a user would, against a real API (set `NOTTE_API_URL` to a test
  deployment and pass `NOTTE_API_KEY` through the environment, as the
  integration tests do). Include one error case when error handling changed.
- **Changed behavior:** the output of the released version (`notte --version`
  shown) next to the output of this branch, for the same command.
- **A bug fix:** the reported error reproduced on the released version, then
  the same command passing on this branch.
- **Integration tests:** the `make test-integration` result for the new or
  changed test, or a link to its CI run on this PR's head.
- **Docs only:** `Not needed - docs only`.

## Format

Start with one line naming where it ran, then the transcript:

```markdown
## Evidence

Tested against a staging API @ abc1234 (`notte` built from this branch).

    $ notte sessions list --page-size 1
    ...
```

- Redact API keys, tokens, cookies, emails, account names and IDs.
- Keep it to text and Mermaid diagrams. Do not upload files.
- When something cannot be shown yet, add one line starting with
  `Pending - <what will be shown, and where>` (before merge) or
  `Not possible before merge - <check> after release` (only possible once
  released).
- Use plain words. No em dashes.
