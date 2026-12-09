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
# Passes when the tag has exactly one draft and no published release, or when
# its only release is already published with GoReleaser's checksums.txt (a
# re-run after a later step, such as the Homebrew formula, failed). Fails in
# every other case, before anything is uploaded.
set -euo pipefail

tag=${1:?usage: check-release-tag.sh vX.Y.Z}
: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"

# The workflow token lists draft releases only with push access (contents: write).
releases=$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases")

# One line per release of this tag: draft, has checksums.txt, URL.
mine=$(jq -r --arg tag "$tag" '.[] | select(.tag_name == $tag)
  | [.draft, ([.assets[].name] | index("checksums.txt") != null), .html_url] | @tsv' <<<"$releases")

drafts=$(awk -F '\t' '$1 == "true" { print $3 }' <<<"$mine")
published=$(awk -F '\t' '$1 == "false" { print $3 }' <<<"$mine")
published_with_files=$(awk -F '\t' '$1 == "false" && $2 == "true" { print $3 }' <<<"$mine")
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
	if [ "$(count "$published")" -eq 1 ] && [ -n "$published_with_files" ]; then
		echo "$tag is already published with its files ($published): re-running GoReleaser on it."
		exit 0
	fi
	echo "::error::$tag has a published release without files ($(paste -sd ' ' - <<<"$published")) and no draft. Releases come from a draft that Prepare release opens. Delete that release and the tag $tag, run Prepare release, then Publish release."
	exit 1
fi

if [ -z "$drafts" ]; then
	echo "::error::$tag has no draft release. Tags are pushed by Publish release, from the draft that Prepare release opens. Delete the tag $tag, run Prepare release, then Publish release."
	exit 1
fi

echo "$tag has one draft release and no published release: $drafts"
