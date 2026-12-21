#!/usr/bin/env bash
# Tests which upgrade backups install-server.sh keeps, without Docker or
# root: room_for_backup and its helpers, on files in a temporary folder.
set -euo pipefail
cd "$(dirname "$0")"

T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT
eval "$(sed -n '/^# How many backups of data/,/^upgrade() {/p' install-server.sh | sed '$d')"

FREE=0 LOG_FILE=/dev/null
free_kb() { echo "$FREE"; }
info() { :; }
die() { echo "died: $2"; exit 1; }
mget() { echo "$HELD"; }

fails=0
# setup N: N backups of 2 MB, 1 the oldest; data/ is 2 MB
setup() {
	INSTALL_DIR="$T/$RANDOM$RANDOM" RESTORE="" MDIR="" HELD=""
	mkdir -p "$INSTALL_DIR/data" "$INSTALL_DIR/backups"
	head -c 2097152 /dev/urandom >"$INSTALL_DIR/data/db"
	touch "$INSTALL_DIR/.env" "$INSTALL_DIR/backups/mine.tar.gz"
	local i
	for i in $(seq 1 "$1"); do
		head -c 2097152 /dev/urandom >"$INSTALL_DIR/backups/data-v0.$i.0-x.tar.gz"
		touch -d "2026-01-0$i" "$INSTALL_DIR/backups/data-v0.$i.0-x.tar.gz"
	done
}
# check NAME WANT: the versions left
check() {
	local got
	got="$(ls "$INSTALL_DIR/backups" | sed -n 's/^data-v0\.\([0-9]\).*/\1/p' | tr -d '\n')"
	if [ "$got" = "$2" ] && [ -f "$INSTALL_DIR/backups/mine.tar.gz" ]; then echo "ok   $1"; else
		echo "FAIL $1: left '$got', want '$2'"; fails=1
	fi
}

PLENTY=99999999
setup 0; FREE=$PLENTY; room_for_backup; check "no backups yet" ""
setup 2; FREE=$PLENTY; room_for_backup; check "room for a third" 12
setup 5; FREE=$PLENTY; room_for_backup; check "keeps two, and the new one makes three" 45
# Needs 2 MB of data and 200 MB spare: 205 MB
setup 2; FREE=206000; room_for_backup; check "short: the older of two goes" 2
setup 1; FREE=$PLENTY; room_for_backup; check "never the newest" 1
setup 5; FREE=100; out="$( (room_for_backup) 2>&1 || true)"; check "too short: none goes" 12345
case "$out" in *"needs 20"?" MB and 1 MB is free"*) echo "ok   says how much" ;; *) echo "FAIL says how much: $out"; fails=1 ;; esac
setup 5; FREE=$PLENTY; RESTORE="$INSTALL_DIR/backups/data-v0.1.0-x.tar.gz"; room_for_backup; check "never the one being restored" 15
setup 5; FREE=$PLENTY; MDIR=x; HELD="$INSTALL_DIR/backups/data-v0.2.0-x.tar.gz"; room_for_backup; check "never a migration's" 25
exit "$fails"
