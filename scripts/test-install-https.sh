#!/bin/sh
# Checks that every download install.sh and import-profile.sh make is limited
# to HTTPS, redirects included, using a fake curl that records its arguments.
#
#   sh scripts/test-install-https.sh

set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# A curl that records each call on one line, answers the latest release lookup
# with a tag URL and writes an empty file for -o, so install.sh reaches every
# download before it fails on the empty checksums file.
mkdir -p "$work/bin"
cat >"$work/bin/curl" <<'EOF'
#!/bin/sh
echo "$*" >>"$FAKE_LOG"
out=""
effective=""
while [ $# -gt 0 ]; do
	case "$1" in
	-o) out=$2; shift ;;
	-w) effective=1; shift ;;
	esac
	shift
done
[ -z "$out" ] || [ "$out" = /dev/null ] || : >"$out"
[ -z "$effective" ] || printf '%s' "https://github.com/nottelabs/notte-cli/releases/tag/v9.9.9"
exit 0
EOF
chmod +x "$work/bin/curl"

# A notte without `profiles sync`, so import-profile.sh downloads the installer.
cat >"$work/bin/notte" <<'EOF'
#!/bin/sh
exit 1
EOF
chmod +x "$work/bin/notte"

failures=0

# check NAME LOG MIN_CALLS: LOG holds at least MIN_CALLS calls, and every one
# restricts both the URL and its redirects to HTTPS.
check() {
	name=$1 log=$2 min_calls=$3
	calls=$(wc -l <"$log" | tr -d ' ') || calls=0
	bad=$(grep -v -e "--proto =https --proto-redir =https" "$log" || true)
	if [ "$calls" -lt "$min_calls" ] || [ -n "$bad" ]; then
		echo "FAIL $name: $calls curl calls (want at least $min_calls), without the HTTPS-only flags:" >&2
		echo "${bad:-none}" >&2
		failures=$((failures + 1))
	else
		echo "ok   $name"
	fi
}

: >"$work/install.log"
env -u NOTTE_VERSION PATH="$work/bin:$PATH" FAKE_LOG="$work/install.log" HOME="$work/home" \
	NOTTE_INSTALL_DIR="$work/dir" sh "$root/install.sh" >/dev/null 2>&1 || true
# The latest release lookup, the archive and checksums.txt.
check install_downloads_https_only "$work/install.log" 3

: >"$work/import.log"
env PATH="$work/bin:$PATH" FAKE_LOG="$work/import.log" HOME="$work/home" NOTTE_TTY=/dev/null \
	NOTTE_INSTALL_DIR="$work/dir" sh "$root/import-profile.sh" notte-profile-abc123 </dev/null >/dev/null 2>&1 || true
check import_profile_downloads_https_only "$work/import.log" 1

[ "$failures" -eq 0 ] || exit 1
