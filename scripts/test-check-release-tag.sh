#!/usr/bin/env bash
# Tests check-release-tag.sh against a fake gh that returns release lists built
# from a real release (testdata/release-tag/release.json, see capture.sh there).
# Creates no release or tag.
#
#   bash scripts/test-check-release-tag.sh
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
real="$root/scripts/testdata/release-tag/release.json"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# gh api --paginate prints one JSON array per page. FAKE_PAGES lists the page
# files to print; FAKE_GH_FAIL makes the call fail like an API error.
mkdir -p "$work/bin"
cat >"$work/bin/gh" <<'EOF'
#!/usr/bin/env bash
echo "$*" >"$FAKE_LOG"
if [ -n "${FAKE_GH_FAIL:-}" ]; then
	echo "gh: HTTP 401: Bad credentials" >&2
	exit 1
fi
for page in $FAKE_PAGES; do cat "$page"; done
EOF
chmod +x "$work/bin/gh"

# Variants of the real release. A draft's html_url names an untagged release
# until it is published.
published=$(jq -c . "$real")
published_empty=$(jq -c '.id = 1 | .assets = []' "$real")
draft=$(jq -c '.id = 2 | .draft = true | .assets = [] | .html_url = "https://github.com/nottelabs/notte-cli/releases/tag/untagged-0123456789abcdef"' "$real")
draft_uploaded=$(jq -c '.id = 2 | .draft = true | .html_url = "https://github.com/nottelabs/notte-cli/releases/tag/untagged-0123456789abcdef"' "$real")
second_draft=$(jq -c '.id = 3 | .draft = true | .assets = [] | .html_url = "https://github.com/nottelabs/notte-cli/releases/tag/untagged-fedcba9876543210"' "$real")
renamed_draft=$(jq -c '.id = 6 | .draft = true | .assets = [] | .name = "Release notes"' "$real")
older=$(jq -c '.id = 4 | .tag_name = "v0.0.92" | .name = "v0.0.92" | .html_url = "https://github.com/nottelabs/notte-cli/releases/tag/v0.0.92"' "$real")
older_draft=$(jq -c '.id = 5 | .draft = true | .tag_name = "v0.0.92" | .name = "v0.0.92" | .assets = []' "$real")
# A draft for another tag that carries this tag's title.
older_draft_titled=$(jq -c '.id = 7 | .draft = true | .tag_name = "v0.0.92" | .assets = [] | .html_url = "https://github.com/nottelabs/notte-cli/releases/tag/untagged-00112233445566778899"' "$real")

# page RELEASE... : writes one page of the release list and prints its path.
page() {
	local file
	file=$(mktemp "$work/page.XXXXXX")
	printf '%s\n' "$@" | jq -cs . >"$file"
	echo "$file"
}
failures=0

# check NAME WANT_STATUS WANT_OUTPUT PAGE... : run the guard for v0.0.93.
check() {
	local name=$1 want_status=$2 want_output=$3 status=0 output
	shift 3
	output=$(env PATH="$work/bin:$PATH" GITHUB_REPOSITORY=nottelabs/notte-cli \
		FAKE_LOG="$work/gh.log" FAKE_PAGES="$*" FAKE_GH_FAIL="${FAKE_GH_FAIL:-}" \
		bash "$root/scripts/check-release-tag.sh" v0.0.93 2>&1) || status=$?
	if [ "$status" != "$want_status" ] || [[ "$output" != *"$want_output"* ]]; then
		echo "FAIL $name: status $status (want $want_status), output:" >&2
		echo "$output" >&2
		echo "want it to contain: $want_output" >&2
		failures=$((failures + 1))
	else
		echo "ok   $name"
	fi
}

check only_draft 0 "one draft release and no published release" \
	"$(page "$older" "$draft")"

check draft_with_files_from_an_earlier_upload 0 "one draft release" \
	"$(page "$draft_uploaded" "$older")"

check draft_on_the_second_page 0 "one draft release" \
	"$(page "$older" "$older_draft")" "$(page "$draft")"

# The v0.0.93 incident: a hand-made published release with no files next to
# the draft that GoReleaser uploads into.
check published_without_files_and_draft 1 "Delete the published release, keep the draft and the tag, then re-run Release" \
	"$(page "$published_empty" "$draft_uploaded" "$older")"

check published_with_files_and_draft 1 "Delete the published release" \
	"$(page "$draft" "$published")"

check published_without_files_only 1 "already has a published release (https://github.com/nottelabs/notte-cli/releases/tag/v0.0.93) and no draft" \
	"$(page "$published_empty" "$older")"

check two_published_releases 1 "and no draft" \
	"$(page "$published" "$published_empty")"

# GoReleaser with use_existing_draft looks only for a draft, so re-running it on
# a published release would create a second release.
check published_with_files_only 1 "re-running Release would create a second release" \
	"$(page "$published" "$older")"

# GoReleaser finds the draft by its title, not its tag.
check renamed_draft 1 "Drafts titled v0.0.93: ." \
	"$(page "$renamed_draft" "$older")"

check another_tags_draft_has_the_title 1 "Drafts titled v0.0.93: https://github.com/nottelabs/notte-cli/releases/tag/untagged-00112233445566778899 https://github.com/nottelabs/notte-cli/releases/tag/untagged-0123456789abcdef." \
	"$(page "$older_draft_titled" "$older")" "$(page "$draft")"

check neither 1 "has no draft release" \
	"$(page "$older" "$older_draft")"

check no_releases 1 "has no draft release" \
	"$(page)"

check two_drafts 1 "has 2 draft releases" \
	"$(page "$draft" "$second_draft")"

FAKE_GH_FAIL=1 check api_error 1 "HTTP 401: Bad credentials" \
	"$(page "$draft")"

if [ "$(cat "$work/gh.log")" != "api --paginate repos/nottelabs/notte-cli/releases" ]; then
	echo "FAIL gh call: $(cat "$work/gh.log")" >&2
	failures=$((failures + 1))
fi

if [ "$failures" -gt 0 ]; then
	echo "$failures failed" >&2
	exit 1
fi
echo "all passed"
