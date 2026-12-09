#!/usr/bin/env bash
# Writes release.json, the public v0.0.93 release as the GitHub API returns it,
# trimmed to the fields check-release-tag.sh reads plus a few to recognize it.
# scripts/test-check-release-tag.sh derives the draft and empty variants from it.
#
#   bash scripts/testdata/release-tag/capture.sh
set -euo pipefail
dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
gh api repos/nottelabs/notte-cli/releases/tags/v0.0.93 \
  --jq '{id, tag_name, name, draft, prerelease, target_commitish, html_url, assets: [.assets[] | {name}]}' \
  | jq . >"$dir/release.json"
