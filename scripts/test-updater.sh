#!/usr/bin/env bash
# Tests how install-server.sh reads the releases feed and which old images an
# upgrade removes, and how it announces that Docktrine stops, without Docker, root or the network.
set -euo pipefail
cd "$(dirname "$0")"

for fn in is_release releases image_tag drop_old_images json_escape write_status update_schedule write_settings refresh_schedule announce_stop interrupted; do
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

# When nightly updates run
SHOWN=""
systemctl() { echo "$SHOWN"; }
SHOWN='TimersCalendar={ OnCalendar=*-*-* 03:00:00 America/New_York ; next_elapse=Thu 2026-12-31 08:00:00 UTC }'
check "a drop-in's time" "$(update_schedule systemd)" "nightly around 03:00 America/New_York"
SHOWN='TimersCalendar={ OnCalendar=*-*-* 04:00:00 ; next_elapse=n/a }'
check "the timer's time" "$(TZ=UTC update_schedule systemd)" "nightly around 04:00 UTC"
SHOWN='TimersCalendar={ OnCalendar=*-*-* 03:00:15 UTC ; next_elapse=n/a }'
check "not on the minute" "$(update_schedule systemd)" "on the schedule *-*-* 03:00:15 UTC"
SHOWN='TimersCalendar={ OnCalendar=Sun *-*-* 03:00:00 ; next_elapse=n/a }
TimersCalendar={ OnCalendar=*-*-* 05:00:00 ; next_elapse=n/a }'
check "two times" "$(update_schedule systemd)" "on the schedule Sun *-*-* 03:00:00; *-*-* 05:00:00"
SHOWN=""; check "no timer" "$(TZ=UTC update_schedule cron)" "nightly around 04:00 UTC"

# What people are told before Docktrine stops
INSTALL_DIR="$(mktemp -d)"; trap 'rm -rf "$REMOVED" "$INSTALL_DIR"' EXIT
UPDATES_SUBDIR=data/updates MDIR="" NOTICE_SECONDS=4 UNATTENDED=0 ANNOUNCED=0 UPDATE_BY="nightly update"
status="$INSTALL_DIR/$UPDATES_SUBDIR/status.json"
busy() { :; }
warn() { echo "$*"; }
die() { write_status failed "$1"; exit 1; }

# A timer that was changed since the installer ran
settings="$INSTALL_DIR/$UPDATES_SUBDIR/settings.json"
mkdir -p "${settings%/*}"
refresh_schedule
check "no settings to refresh" "$([ -e "$settings" ] || echo none)" none
SHOWN='TimersCalendar={ OnCalendar=*-*-* 04:00:00 UTC ; next_elapse=n/a }'
write_settings true systemd
SHOWN='TimersCalendar={ OnCalendar=*-*-* 03:00:00 America/New_York ; next_elapse=n/a }'
refresh_schedule
check "the schedule again" "$(cat "$settings")" '{"enabled":true,"policy":"minor","schedule":"nightly around 03:00 America/New_York","manager":"systemd"}'

# It looks 10 times, a second apart, and then goes on
SLEPT="$INSTALL_DIR/slept"
said="$(NOTICE_SECONDS=60; sleep() { echo "$1" >>"$SLEPT"; }; announce_stop v0.4.8)"
check "a release that can't tell anyone isn't waited for" "$said$(wc -l <"$SLEPT")" 10
NOTICE_SECONDS=4

# Docktrine's part: writes what it announced
announcer() {
	local i at
	for i in $(seq 40); do
		at="$(sed -n 's/^{"at":"\([^"]*\)","outcome":"updating".*"stops_at".*/\1/p' "$status" 2>/dev/null)" || true
		if [ -n "$at" ]; then echo "updating $at" >"$INSTALL_DIR/$UPDATES_SUBDIR/announced"; return; fi
		sleep 0.1
	done
}
rm -f "$status"; announcer & start=$SECONDS
announce_stop v0.4.8 >"$INSTALL_DIR/said"; wait
check "gives them the notice" "$([ $((SECONDS - start)) -ge 3 ] && cat "$INSTALL_DIR/said")" "Told everyone that Docktrine is about to stop; it does in a minute"
check "by hand" "$(grep -c '"message":"Updating from v0.4.8 to v0.4.9 (by hand)".*"stops_at":"20[0-9T:-]*Z"}$' "$status")" 1
write_status updated "a \"quoted\" word" v0.4.9
check "no time to stop after it" "$(grep -c '"message":"a \\"quoted\\" word","version":"v0.4.9","by":"by hand"}$' "$status")" 1

# Stopped with Ctrl+C or systemctl stop during the notice
rm -f "$status"; announcer &
(NOTICE_SECONDS=30; announce_stop v0.4.8 >/dev/null) & pid=$!
sleep 2; kill -TERM "$pid"; wait "$pid" && r=0 || r=$?
check "stopped during the notice" "$r $(sed 's/.*"outcome":"\([a-z]*\)".*/\1/' "$status")" "1 failed"

# And after it, while Docktrine is stopped
rm -f "$status"; announcer &
(NOTICE_SECONDS=1; announce_stop v0.4.8 >/dev/null; STOPPING=1; for i in $(seq 100); do sleep 0.1; done) & pid=$!
sleep 4; kill -TERM "$pid"; wait "$pid" && r=0 || r=$?
check "stopped after the notice" "$r $(sed 's/.*"outcome":"\([a-z]*\)","message":"\([^"]*\)".*/\1 \2/' "$status")" "1 failed The update was interrupted while Docktrine was stopped for it."
exit "$fails"
