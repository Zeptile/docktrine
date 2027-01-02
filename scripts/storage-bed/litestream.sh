#!/usr/bin/env bash
# Litestream on node 4 of a test bed (bed.sh up vms 4), beside a small program
# that writes to SQLite, with its copy in the engine on nodes 1 to 3
# (engines.sh up garage safe 1 2 3) and in a stand-in for outside S3.
#
#   litestream.sh up [engine] [s3]          # a database and a Litestream for each (both)
#   litestream.sh rounds COUNT app|litestream|node|store   # what stops while rows are written
#   litestream.sh gone pause|drop|refuse|full SECONDS       # the copy can't be written for so long
#   litestream.sh vanish SECONDS            # a node of the engine is gone: how far behind is the copy?
#   litestream.sh move                      # an orderly stop: is the last row there?
#   litestream.sh past                      # back to an earlier moment
#   litestream.sh big MB                    # a large database: first copy, memory, restore
#   litestream.sh many COUNT                # memory and requests with so many databases
#   litestream.sh idle SECONDS              # requests while nothing is written
#   litestream.sh check                     # restore here, and compare with the live ones
#   litestream.sh down                      # Litestream, the databases and the stand-in
#
# What is lost is counted twice: from the copy alone, as when the node never
# comes back, and after the node is back and Litestream went on.
#
# app and litestream are killed, node has its power cut, store is a power cut
# of all nodes with the engine. `gone` makes the copy hang (pause), not answer
# at all (drop; the stand-in only pauses) or refuse the key (refuse, only
# Garage), or fills the disk of the databases meanwhile (full, which also
# pauses; LEFT (20) is how many MB stay free).
#
# Settings: RATE (20) transactions a second of SIZE (1000) bytes, SYNCHRONOUS
# (FULL), SYNC (1s, Litestream's sync-interval), DB_EXTRA and REPLICA_EXTRA
# (more YAML lines for Litestream), LITESTREAM and VERSITY (images).
# NODE (3) is the one that vanishes. RESTART=yes kills and starts Litestream
# halfway through `gone`.
# What happened is in WORK (/tmp/PREFIX): litestream.tsv and logs/.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
export PREFIX="${PREFIX:-storage-bed}"
number="$(grep -o '[0-9]*$' <<<"$PREFIX" || true)"
net="${NET:-172.30.$((10#${number:-0} % 256))}"
work="${WORK:-/tmp/$PREFIX}"
image="${LITESTREAM:-litestream/litestream:0.5.22}"
versity="${VERSITY:-versity/versitygw:v1.12.0}"
app=4 # its node

# The bed's own key, as in engines.sh
key=GK0123456789abcdef01234567
secret=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef

say() { printf '== %s  %s\n' "$(date +%T)" "$*" >&2; }
die() { echo "litestream.sh: $*" >&2; exit 1; }
bed() { "$here/bed.sh" "$@"; }
on() { docker exec -i "$PREFIX-n$1" on "${@:2}"; }
now() { date +%s%3N; }
mkdir -p "$work/logs" "$work/restored"
copies="$(cat "$work/copies" 2>/dev/null || true)"
engine="$(cut -d' ' -f1 "$work/engine" 2>/dev/null || true)"

name() { [ "$1" = s3 ] && echo s3 || echo "$engine"; }
endpoint() {
	case "$(name "$1")" in
	s3) echo "http://$net.100:7070" ;;
	garage) echo "http://$net.11:3900" ;;
	*) echo "http://$net.11:8333" ;;
	esac
}
metrics_port() { [ "$1" = s3 ] && echo 9091 || echo 9090; }

replica() { # replica COPY PATH: where to, as YAML
	cat <<-YAML
		type: s3
		bucket: files
		path: $2
		endpoint: $(endpoint "$1")
		region: garage
		force-path-style: true
		access-key-id: $key
		secret-access-key: $secret
		sync-interval: ${SYNC:-1s}
	YAML
	[ -z "${REPLICA_EXTRA:-}" ] || printf '%b\n' "$REPLICA_EXTRA"
}

config() { # config COPY DATABASE...: litestream.yml, each database at a path of its own
	local copy="$1" db
	shift
	printf 'addr: ":%s"\n%b\ndbs:\n' "$(metrics_port "$copy")" "${GLOBAL_EXTRA:-}"
	for db in "$@"; do
		printf '  - path: %s\n' "$db"
		[ -z "${DB_EXTRA:-}" ] || printf '%b\n' "$DB_EXTRA" | sed 's/^/    /'
		printf '    replica:\n'
		replica "$copy" "$(stream "$copy" "$db")" | sed 's/^/      /'
	done
}
# A new stream for each `up`, so that no test finds what another left
stream() { echo "$(cat "$work/stream")/$1$(tr / - <<<"${2#/data/app-"$1"}")"; }

run() { # run COPY: Litestream for it, with the configuration that is there
	on "$app" docker run -d --name "litestream-$1" --network host --restart always \
		-v "/data/app-$1:/data/app-$1" -v "/etc/litestream-$1.yml:/etc/litestream.yml:ro" \
		"$image" replicate </dev/null >/dev/null
}

build() {
	[ -x "$work/rows" ] && [ "$work/rows" -nt "$here/rows/main.go" ] ||
		(cd "$here" && go build -tags netgo,osusergo,sqlite_omit_load_extension \
			-ldflags '-linkmode external -extldflags -static' -o "$work/rows" ./rows)
	bed copy "$app" "$work/rows" /usr/local/bin/rows
}

stand_in() {
	[ -z "$(docker ps -q --filter "name=^$PREFIX-s3$")" ] || return 0
	docker run -d --name "$PREFIX-s3" --label "docktrine.storage-bed.beside=$PREFIX" --network "$PREFIX" --ip "$net.100" \
		-v /data -e "ROOT_ACCESS_KEY=$key" -e "ROOT_SECRET_KEY=$secret" --entrypoint sh "$versity" \
		-c 'mkdir -p /data/files && exec versitygw --region garage --access-log /tmp/access posix /data' >/dev/null
}

up() {
	copies="${*:-engine s3}"
	local copy
	build
	echo "$copies" >"$work/copies"
	echo "app-$(date +%s)" >"$work/stream"
	for copy in $copies; do
		[ "$copy" != s3 ] || stand_in
		on "$app" mkdir -p "/data/app-$copy" </dev/null
		config "$copy" "/data/app-$copy/app.db" | on "$app" sh -c "cat >/etc/litestream-$copy.yml"
		on "$app" rows write -db "/data/app-$copy/app.db" -count 200 -rate 0 </dev/null 2>/dev/null
		run "$copy"
	done
	on "$app" sync </dev/null
	check
}

down() {
	on "$app" sh -c 'docker ps -aq --filter name=litestream- | xargs -r docker rm -f >/dev/null; rm -rf /data/app-*; sync' </dev/null
	docker rm -fv "$PREFIX-s3" >/dev/null 2>&1 || true
	rm -rf "$work/copies" "$work/stream" "$work/restored"
}

each() { # each COMMAND...: for every copy at the same time, its name last
	local copy waiting=() failed=0
	for copy in $copies; do "$@" "$copy" </dev/null & waiting+=($!); done
	for copy in "${waiting[@]}"; do wait "$copy" || failed=1; done
	return $failed
}

# --- writing, restoring and comparing

writer() { # writer LIST SECONDS COPY: what is confirmed is listed here
	on "$app" rows write -db "/data/app-$3/app.db" -list - -for "$2s" -rate "${RATE:-20}" -size "${SIZE:-1000}" \
		-synchronous "${SYNCHRONOUS:-FULL}" >>"$work/logs/$1-$3.list" 2>"$work/logs/$1-$3.writer" || true
}

restore() { # restore COPY NAME [OPTION...]: on this machine, from the copy alone
	local copy="$1" to="$work/restored/$1-$2"
	rm -f "$to" "$to"-*
	replica "$copy" "$(stream "$copy" "/data/app-$copy/app.db")" | sed 's/^/      /' |
		{ printf 'dbs:\n  - path: /data/app.db\n    replica:\n'; cat; } >"$work/restore-$copy.yml"
	docker run --rm --network host --user "$(id -u)" -v "$work/restored:/restored" -v "$work/restore-$copy.yml:/etc/litestream.yml:ro" \
		"$image" restore -o "/restored/$copy-$2" "${@:3}" /data/app.db >"$work/logs/restore-$copy-$2" 2>&1
}

field() { sed -n "s/.*\b$1=\([^ ]*\).*/\1/p"; }
live() { on "$app" rows check -db "/data/app-$1/app.db" </dev/null 2>&1; }

caught_up() { # caught_up SECONDS COPY: until the copy is the live database; says how long it took
	local began=$SECONDS want got=""
	want="$(live "$2" | field hash)"
	[ -n "$want" ] || { echo "the live database is damaged"; return 1; }
	while [ $((SECONDS - began)) -lt "$1" ]; do
		if restore "$2" now; then
			got="$("$work/rows" check -db "$work/restored/$2-now" 2>&1 || true)"
			[[ "$got" != *damaged* ]] || { echo "the copy is damaged: $got"; return 1; }
			[ "$(field hash <<<"$got")" != "$want" ] || { echo "$((SECONDS - began))"; return; }
		fi
		sleep 1
	done
	echo "never the same in $1 s: live $want, copy ${got:-not restored: $(tail -1 "$work/logs/restore-$2-now" | cut -c1-200)}"
	return 1
}

check() {
	one() { local took; took="$(caught_up "${WAIT:-60}" "$1")" && echo "$(name "$1"): the same after $took s" || { echo "$(name "$1"): WRONG, $took"; return 1; }; }
	each one
}

# --- rounds

rounds() {
	local total="${1:-}" kind="${2:-}" r round copy waiting offset
	[[ "$total" =~ ^[0-9]+$ && "$kind" =~ ^(app|litestream|node|store)$ ]] || die "rounds takes a count, and app, litestream, node or store"
	offset="$(ls "$work/logs" | sed -n "s/^$kind-\([0-9]*\)-.*list$/\1/p" | sort -n | tail -1)"
	[ -e "$work/litestream.tsv" ] || printf 'copy\tkind\tround\tsynchronous\tsync\tconfirmed\tlost_with_node\tlost_s\tlost_by_sqlite\tsame_after_s\tnote\n' >"$work/litestream.tsv"
	for r in $(seq "$total"); do
		round="$kind-$((${offset:-0} + r))"
		waiting=()
		for copy in $copies; do writer "$round" 12 "$copy" & waiting+=($!); done
		sleep "$((4 + RANDOM % 4)).$((RANDOM % 10))"
		case "$kind" in
		app) on "$app" pkill -KILL -x rows </dev/null || true ;;
		litestream)
			for copy in $copies; do on "$app" docker kill "litestream-$copy" </dev/null >/dev/null & done
			sleep "$((RANDOM % 3)).$((RANDOM % 10))"
			for copy in $copies; do on "$app" docker start "litestream-$copy" </dev/null >/dev/null; done
			;;
		node) bed cut "$app" ;;
		store) bed cut 1 2 3; sleep 3; bed start 1 2 3 ;;
		esac
		for copy in "${waiting[@]}"; do wait "$copy" || true; done
		finish() { # finish COPY: one line for it
			local copy="$1" gone=- took note="" list="$work/logs/$round-$1.list" alone="lost=- lost_s=-" kept="lost=-"
			if [ "$kind" = node ]; then
				if restore "$copy" alone; then
					alone="$("$work/rows" check -db "$work/restored/$copy-alone" -list "$list" 2>&1)" || note+="the copy was damaged: $alone;"
				else
					note+="no restore: $(tail -1 "$work/logs/restore-$copy-alone" | cut -c1-200);"
				fi
			fi
			echo "$alone" >"$work/logs/$round-$copy.alone"
			echo "$note" >"$work/logs/$round-$copy.note"
		}
		each finish
		[ "$kind" != node ] || bed start "$app"
		after() {
			local copy="$1" took note list="$work/logs/$round-$1.list" alone kept
			alone="$(cat "$work/logs/$round-$copy.alone")" note="$(cat "$work/logs/$round-$copy.note")"
			kept="$(on "$app" rows check -db "/data/app-$copy/app.db" -list - <"$list" 2>&1)" || note+="the live database is damaged: $kept;"
			[ "$kind" = store ] || writer "$round-after" 3 "$copy"
			took="$(caught_up "${WAIT:-90}" "$copy")" || { note+="$took;"; took=never; }
			printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$(name "$copy")" "$kind" "${round#*-}" "${SYNCHRONOUS:-FULL}" "${SYNC:-1s}" \
				"$(wc -l <"$list")" "$(field lost <<<"$alone")" "$(field lost_s <<<"$alone")" "$(field lost <<<"$kept")" "$took" "$note" | tee -a "$work/litestream.tsv"
			[ "$took" != never ] || on "$app" docker logs --tail 200 "litestream-$copy" </dev/null >"$work/logs/$round-$copy.litestream" 2>&1
		}
		each after
	done
}

disk() { # disk COPY: MB of the database, its -wal, and what Litestream keeps
	on "$app" sh -c "cd /data/app-$1 && echo \$(du -k app.db | cut -f1) \$(du -k app.db-wal 2>/dev/null | cut -f1) \$(du -sk .app.db-litestream | cut -f1)" </dev/null |
		awk '{printf "database %.1f MB, -wal %.1f MB, Litestream %.1f MB", $1/1024, $2/1024, $3/1024}'
}
memory() { # memory COPY: now and at most, MB
	on "$app" sh -c "cat /proc/\$(docker inspect -f '{{.State.Pid}}' litestream-$1)/status" </dev/null |
		awk '/VmRSS/ {r=$2} /VmHWM/ {h=$2} END {printf "memory %.0f MB, at most %.0f", r/1024, h/1024}'
}
down_up() { # down_up away|back KIND COPY
	case "$1 $2 $(name "$3")" in
	"away drop s3" | "away pause s3" | "away full s3") docker pause "$PREFIX-s3" >/dev/null ;;
	"back drop s3" | "back pause s3" | "back full s3") docker unpause "$PREFIX-s3" >/dev/null ;;
	"away drop "*) for n in 1 2 3; do bed unplug $n; done ;;
	"back drop "*) for n in 1 2 3; do bed plug $n; done ;;
	"away pause "* | "away full "*) for n in 1 2 3; do on $n docker pause engine </dev/null >/dev/null & done; wait ;;
	"back pause "* | "back full "*) for n in 1 2 3; do on $n docker unpause engine </dev/null >/dev/null & done; wait ;;
	"away refuse garage") "$here/engines.sh" tool 1 bucket deny files --read --write --owner --key bed >/dev/null ;;
	"back refuse garage") "$here/engines.sh" tool 1 bucket allow files --read --write --owner --key bed >/dev/null ;;
	*) say "$2 isn't tried on $(name "$3")" ;;
	esac
}

gone() {
	local kind="${1:-}" seconds="${2:-}" copy writing=() began s step
	[[ "$kind" =~ ^(pause|drop|refuse|full)$ && "$seconds" =~ ^[0-9]+$ ]] || die "gone takes pause, drop, refuse or full, and seconds"
	for copy in $copies; do
		rm -f "$work/logs/gone-$copy.list"
		writer gone "$((seconds + 10))" "$copy" & writing+=($!)
	done
	sleep 5
	each down_up away "$kind"
	[ "$kind" != full ] || bed fill "$app" "${LEFT:-20}" >/dev/null
	began=$SECONDS step=$((seconds / 4))
	for s in 1 2 3 4; do
		[ "$s" != 3 ] || [ "${RESTART:-no}" = no ] || for copy in $copies; do on "$app" sh -c "docker kill litestream-$copy && docker start litestream-$copy" </dev/null >/dev/null; done
		sleep $((s * step - (SECONDS - began) > 0 ? s * step - (SECONDS - began) : 0))
		for copy in $copies; do echo "  $(name "$copy") away for $((SECONDS - began)) s: $(disk "$copy"), $(memory "$copy"), $(wc -l <"$work/logs/gone-$copy.list") confirmed"; done
	done
	[ "$kind" != full ] || bed unfill "$app"
	each down_up back "$kind"
	for copy in "${writing[@]}"; do wait "$copy" || true; done
	for copy in $copies; do
		echo "  $(name "$copy") writer: $(tail -1 "$work/logs/gone-$copy.writer")"
		grep 'not confirmed' "$work/logs/gone-$copy.writer" | sed 's/.*row [0-9]*: //' | sort | uniq -c | head -3 || true
	done
	WAIT="${WAIT:-180}" check || true
	for copy in $copies; do
		on "$app" docker logs --since "$((SECONDS - began + 5))s" "litestream-$copy" </dev/null >"$work/logs/gone-$kind-$copy.litestream" 2>&1
		echo "  $(name "$copy") now: $(disk "$copy"), $(memory "$copy"), restarts $(on "$app" docker inspect -f '{{.RestartCount}}' "litestream-$copy" </dev/null)"
		grep -o 'level=\(ERROR\|WARN\) msg="[^"]*"' "$work/logs/gone-$kind-$copy.litestream" | sort | uniq -c | sort -rn | head -4 || true
	done
}

vanish() { # how many rows, and seconds, the copy is behind, every few seconds
	local seconds="${1:-90}" copy="${copies%% *}" writing began end list
	list="$work/logs/vanish-$copy.list"
	rm -f "$list"
	writer vanish "$((seconds + 25))" "$copy" & writing=$!
	sleep 5
	began=$SECONDS
	for end in 5 $((seconds + 5)) $((seconds + 15)); do
		while [ $((SECONDS - began)) -lt "$end" ]; do
			cp "$list" "$work/vanish-now"
			if restore "$copy" vanish; then
				echo "  $((SECONDS - began)) s: $("$work/rows" check -db "$work/restored/$copy-vanish" -list "$work/vanish-now" 2>&1 | grep -o 'lost=[0-9]* lost_s=[0-9.]*')"
			else
				echo "  $((SECONDS - began)) s: no answer to a restore"
			fi
			sleep 3
		done
		case "$end" in
		5) bed unplug "${NODE:-3}"; echo "node ${NODE:-3} is gone" ;;
		$((seconds + 5))) bed plug "${NODE:-3}"; echo "node ${NODE:-3} is back" ;;
		esac
	done
	wait $writing || true
	check
}

move() { # an orderly stop: app first, then Litestream, which sends the rest
	one() {
		local began took
		rm -f "$work/logs/move-$1.list"
		writer move 8 "$1"
		began="$(now)"
		on "$app" docker stop -t 60 "litestream-$1" </dev/null >/dev/null
		took=$(($(now) - began))
		restore "$1" moved || { echo "$(name "$1"): no restore"; return 1; }
		echo "$(name "$1"): stopped in $took ms, $("$work/rows" check -db "$work/restored/$1-moved" -list "$work/logs/move-$1.list" 2>&1)"
		on "$app" docker start "litestream-$1" </dev/null >/dev/null
	}
	each one
}

past() {
	one() {
		local at expect got
		rm -f "$work/logs/past-$1.list"
		writer past 20 "$1"
		sleep 3
		at="$(sed -n '200p' "$work/logs/past-$1.list" | cut -d' ' -f2)" expect="$(sed -n '200p' "$work/logs/past-$1.list" | cut -d' ' -f1)"
		restore "$1" past -timestamp "$(date -u -d "@$((at / 1000)).$(printf '%03d' $((at % 1000)))" +%Y-%m-%dT%H:%M:%S.%3NZ)" ||
			{ echo "$(name "$1"): $(tail -1 "$work/logs/restore-$1-past")"; return 1; }
		got="$("$work/rows" check -db "$work/restored/$1-past")"
		echo "$(name "$1"): asked for the moment of row $expect, got row $(field newest <<<"$got"), $(field integrity <<<"$got")"
	}
	each one
}

requests() { curl -s "http://$net.1$app:$(metrics_port "$1")/metrics" | awk '/^litestream_replica_operation_total/ {split($1, a, "operation=\""); split(a[2], b, "\""); n[b[1]] += $2} END {for (o in n) printf "%s %d  ", o, n[o]; print ""}'; }

big() {
	local mb="${1:-}"
	[[ "$mb" =~ ^[0-9]+$ ]] || die "big takes MB"
	one() {
		local began copy="$1"
		on "$app" docker stop "litestream-$copy" </dev/null >/dev/null
		on "$app" rows write -db "/data/app-$copy/app.db" -count $((mb * 1024 / 64)) -rate 0 -size 64000 -synchronous NORMAL </dev/null 2>"$work/logs/big-$copy"
		on "$app" docker start "litestream-$copy" </dev/null >/dev/null
		began="$(now)"
		WAIT=600 caught_up 600 "$copy" >/dev/null || { echo "$(name "$copy"): never there"; return 1; }
		echo "$(name "$copy"): $mb MB more: the copy had it within $((($(now) - began) / 1000)) s, $(disk "$copy"), $(memory "$copy")"
	}
	for copy in $copies; do one "$copy"; restoring "$copy"; done
}

restoring() { # restoring COPY: on the app's node, as it would be for real
	on "$app" sh -s "$1" "$image" "$(stream "$1" "/data/app-$1/app.db")" <<-'EOS' | sed "s/^/$(name "$1"): /"
		sed "s#path: /data/app-$1/app.db#path: /data/restored/app.db#" /etc/litestream-$1.yml >/etc/restore.yml
		mkdir -p /data/restored; rm -f /data/restored/*
		sync; echo 3 >/proc/sys/vm/drop_caches
		began=$(date +%s%3N)
		docker run --name restoring --network host -v /data/restored:/data/restored -v /etc/restore.yml:/etc/litestream.yml:ro $2 restore /data/restored/app.db >/dev/null 2>&1 &
		most=0
		while kill -0 $! 2>/dev/null; do
			pid=$(docker inspect -f '{{.State.Pid}}' restoring 2>/dev/null)
			m=$(awk '/VmHWM/ {print $2}' /proc/${pid:-0}/status 2>/dev/null); [ "${m:-0}" -le $most ] || most=$m
			sleep 0.1
		done
		wait $! || docker logs --tail 3 restoring
		echo "restored $(du -m /data/restored/app.db | cut -f1) MB in $(($(date +%s%3N) - began)) ms, at most $((most / 1024)) MB of memory"
		docker rm restoring >/dev/null; rm -rf /data/restored
	EOS
}

many() {
	local count="${1:-}" copy="${copies%% *}" i before
	[[ "$count" =~ ^[0-9]+$ ]] || die "many takes a count"
	on "$app" sh -c "docker rm -f litestream-$copy >/dev/null; for i in \$(seq $count); do rows write -db /data/app-$copy/many-\$i.db -count 20 -rate 0 2>/dev/null; done" </dev/null
	config "$copy" $(seq -f "/data/app-$copy/many-%g.db" "$count") | on "$app" sh -c "cat >/etc/litestream-$copy.yml"
	run "$copy"
	sleep 20
	echo "$(name "$copy"), $count databases, quiet: $(memory "$copy"), $(processor "$copy" 10)"
	on "$app" sh -c "for i in \$(seq $count); do rows write -db /data/app-$copy/many-\$i.db -rate 2 -for 25s >/dev/null 2>&1 & done; wait" </dev/null &
	sleep 10
	echo "$(name "$copy"), $count databases, 2 writes a second each: $(memory "$copy"), $(processor "$copy" 10)"
	wait
	echo "  requests: $(requests "$copy")"
}
processor() { # processor COPY SECONDS
	on "$app" sh -c "p=\$(docker inspect -f '{{.State.Pid}}' litestream-$1); a=\$(awk '{print \$14+\$15}' /proc/\$p/stat); sleep $2; b=\$(awk '{print \$14+\$15}' /proc/\$p/stat); echo \$(((b-a)/$2))% of a core" </dev/null
}

idle() {
	local copy
	for copy in $copies; do echo "$(name "$copy") before: $(requests "$copy")"; done
	sleep "${1:-60}"
	for copy in $copies; do echo "$(name "$copy") after ${1:-60} s: $(requests "$copy")"; done
}

command="${1:-}"
[ $# = 0 ] || shift
case "$command" in
up | down | check | rounds | gone | vanish | move | past | big | many | idle) "$command" "$@" ;;
config | restoring | memory | disk | requests | restore) "$command" "$@" ;;
*)
	sed -n '/^# *litestream.sh up/,/^set/{/^set/d;s/^# \{0,1\}//;p}' "$0"
	exit 2
	;;
esac
