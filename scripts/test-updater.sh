#!/usr/bin/env bash
# Tests how install-server.sh reads the releases feed and which old images an
# upgrade removes, without Docker, root or the network.
set -euo pipefail
cd "$(dirname "$0")"

for fn in is_release releases image_tag drop_old_images; do
	eval "$(sed -n "/^$fn() {/,/^}/p" install-server.sh)"
done
GITHUB_REPO=Zeptile/docktrine DEFAULT_IMAGE_REPO=ghcr.io/zeptile/docktrine LOG_FILE=/dev/null

fails=0
# check NAME GOT WANT
check() {
	if [ "$2" = "$3" ]; then echo "ok   $1"; else
		echo "FAIL $1: got '$2', want '$3'"; fails=1
	fi
}

FEED="" CURL=0
curl() {
	local tag
	for tag in $FEED; do echo "<link href=\"https://github.com/$GITHUB_REPO/releases/tag/$tag\"/>"; done
	return "$CURL"
}
# list: the releases on one line, or "failed"
list() { local out; if out="$(releases)"; then echo $out; else echo failed; fi; }

FEED="v0.4.8 v0.4.7"; check "versions" "$(list)" "v0.4.8 v0.4.7"
FEED="v0.4.8 v0.4.7 patches-2026-12-20"; check "patches last" "$(list)" "v0.4.8 v0.4.7"
FEED="patches-2026-12-20 v0.4.8 patches-2026-12-19 v0.4.7"; check "patches first and between" "$(list)" "v0.4.8 v0.4.7"
CURL=22; check "GitHub can't be reached" "$(list)" failed

R=$DEFAULT_IMAGE_REPO
IMAGES="$R:v0.4.9 $R:v0.4.8 $R-lb:v0.4.8 $R:v0.4.7 $R-lb:v0.4.7 $R-wg:v0.4.6 $R-wg:v0.4.5 $R:latest $R:<none> postgres:15 mirror.example.com/docktrine:v0.4.7"
REMOVED="$(mktemp)"; trap 'rm -f "$REMOVED"' EXIT
docker() {
	case "$1" in
	images) printf '%s\n' $IMAGES ;;
	rmi)
		[ "$#" -eq 2 ] || { echo "FAIL rmi with options: $*" >&2; return 1; }
		[ "$2" != "$R-wg:v0.4.5" ] || return 1 # in use
		echo "$2" >>"$REMOVED" ;;
	esac
}
info() { echo "$*"; }
TARGET_VERSION=v0.4.9 CURRENT_IMAGE=$R:v0.4.8
said="$(drop_old_images)"
check "earlier releases go, nothing else" "$(tr '\n' ' ' <"$REMOVED")" "$R:v0.4.7 $R-lb:v0.4.7 $R-wg:v0.4.6 "
check "says how many" "$said" "Removed 3 images of earlier Docktrine releases"
IMAGES=""; check "no images" "$(drop_old_images)" ""
exit "$fails"
