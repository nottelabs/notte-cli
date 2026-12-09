#!/usr/bin/env bash
# Checks the releases of a tag before release.yml runs GoReleaser on it.
#
#   GITHUB_REPOSITORY=owner/repo GH_TOKEN=... scripts/check-release-tag.sh vX.Y.Z
#
# prepare-release.yml opens a draft for the tag and publish-release.yml pushes
# the tag. GoReleaser (use_existing_draft) uploads the files into that draft and
# then publishes it. That fails if the tag also has a published release, for
# example one created by hand: the upload lands in the draft, publishing it
# fails, and the published release stays "Latest" with no files, so install.sh
# gets a 404.
#
# Passes only when the tag has exactly one draft, titled with the tag (GoReleaser
# finds the draft by title), and no published release. Fails in every other
# case, before anything is uploaded.
set -euo pipefail

tag=${1:?usage: check-release-tag.sh vX.Y.Z}
: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"

# The workflow token lists draft releases only with push access (contents: write).
releases=$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases")

# One line per release of this tag: draft, ID, URL.
mine=$(jq -r --arg tag "$tag" '.[] | select(.tag_name == $tag) | [.draft, .id, .html_url] | @tsv' <<<"$releases")

drafts=$(awk -F '\t' '$1 == "true" { print $3 }' <<<"$mine")
published=$(awk -F '\t' '$1 == "false" { print $3 }' <<<"$mine")
count() { awk 'NF { n++ } END { print n + 0 }' <<<"$1"; }

if [ "$(count "$drafts")" -gt 1 ]; then
	echo "::error::$tag has $(count "$drafts") draft releases: $(paste -sd ' ' - <<<"$drafts"). Delete all but one, then re-run Release."
	exit 1
fi

if [ -n "$published" ] && [ -n "$drafts" ]; then
	echo "::error::$tag already has a published release ($(paste -sd ' ' - <<<"$published")) next to its draft ($drafts). GoReleaser would upload into the draft and then fail to publish it, leaving the published release without files. Delete the published release, keep the draft and the tag, then re-run Release."
	exit 1
fi

if [ -n "$published" ]; then
	echo "::error::$tag already has a published release ($(paste -sd ' ' - <<<"$published")) and no draft. GoReleaser uploads only into a draft, so re-running Release would create a second release and fail to publish it. If that release has its files, retry only the step that failed (such as the Homebrew formula). Otherwise delete it and the tag $tag, run Prepare release, then Publish release."
	exit 1
fi

if [ -z "$drafts" ]; then
	echo "::error::$tag has no draft release. Tags are pushed by Publish release, from the draft that Prepare release opens. Delete the tag $tag, run Prepare release, then Publish release."
	exit 1
fi

# GoReleaser uploads into the first draft titled with the tag, whatever its tag.
titled=$(jq -r --arg tag "$tag" '.[] | select(.draft and .name == $tag) | [.id, .html_url] | @tsv' <<<"$releases")
if [ "$(cut -f 1 <<<"$titled")" != "$(awk -F '\t' '$1 == "true" { print $2 }' <<<"$mine")" ]; then
	echo "::error::GoReleaser uploads into the draft titled $tag, which must be the draft for $tag ($drafts). Drafts titled $tag: $(cut -f 2 <<<"$titled" | paste -sd ' ' -). Title the draft for $tag as $tag, and retitle or delete the others, then re-run Release."
	exit 1
fi

echo "$tag has one draft release and no published release: $drafts"
