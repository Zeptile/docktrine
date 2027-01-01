#!/usr/bin/env bash
# Garage or SeaweedFS on a test bed that is up (bed.sh up), with three copies,
# and rounds of power cuts while objects are written.
#
#   engines.sh up garage|seaweedfs [plain|safe]   # plain: as it comes
#   engines.sh rounds COUNT one|two|all|kill      # which nodes lose power
#   engines.sh check                              # every object, through every node
#   engines.sh repair                             # the engine's own repairs
#   engines.sh memory
#   engines.sh gone                               # node 2 vanishes, and GONE (20) s without it
#   engines.sh full one|all                       # no room left, while objects are written
#   engines.sh lose one|all index|everything      # its metadata, or the whole disk
#   engines.sh tool N ARGUMENTS...                # garage ..., or a weed shell command
#   engines.sh down                               # the engine and its data
#
# safe is each engine with what it has against power cuts:
#   garage     metadata_fsync and data_fsync
#   seaweedfs  an fsync for every write, and the file index (leveldb3) with an
#              owner for the bucket and two copies to wait for
# REPAIR=no waits 30 s in place of every repair.
# Garage takes a snapshot of its metadata by itself every SNAPSHOT (10min).
#
# `kill` stops every process on one node, in place of its power.
#
# What happened is in WORK (/tmp/PREFIX): rounds.tsv, lost (every object that
# was still wrong after the repair), lists/ and logs/.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
export PREFIX="${PREFIX:-storage-bed}"
number="$(grep -o '[0-9]*$' <<<"$PREFIX" || true)"
net="${NET:-172.30.$((10#${number:-0} % 256))}"
work="${WORK:-/tmp/$PREFIX}"
garage_image="${GARAGE:-dxflrs/garage:v2.6.0}"
seaweedfs_image="${SEAWEEDFS:-chrislusf/seaweedfs:4.60}"

# Only ever used on a bed
export AWS_ACCESS_KEY_ID=GK0123456789abcdef01234567 AWS_REGION=garage
export AWS_SECRET_ACCESS_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef

say() { printf '== %s  %s\n' "$(date +%T)" "$*" >&2; }
die() { echo "engines.sh: $*" >&2; exit 1; }
bed() { "$here/bed.sh" "$@"; }
on() { docker exec -i "$PREFIX-n$1" on "${@:2}"; }
each() { # each FUNCTION: for all nodes at the same time
	local n waiting=() failed=0
	for n in $nodes; do "$1" "$n" </dev/null & waiting+=($!); done
	for n in "${waiting[@]}"; do wait "$n" || failed=1; done
	return $failed
}

nodes="$(docker ps -a --filter "label=docktrine.storage-bed=$PREFIX" --format '{{.Label "docktrine.storage-bed.node"}}' | sort -n)"
[ -n "$nodes" ] || die "$PREFIX isn't up: bed.sh up vms 3"
mkdir -p "$work/lists" "$work/logs"
if [ -e "$work/engine" ]; then read -r engine config <"$work/engine"; fi

url() { # url N
	case "$engine" in garage) echo "http://$net.1$1:3900/files" ;; *) echo "http://$net.1$1:8333/files" ;; esac
}

tool() { # tool N ARGUMENTS...
	case "$engine" in
	garage) on "$1" docker exec -e RUST_LOG=error engine /garage "${@:2}" ;;
	*) printf 'lock\n%s\nunlock\n' "${*:2}" | on "$1" docker exec -i engine timeout "${SHELL_TIME:-15}" weed shell -master="$net.1$1:9333" ;;
	esac
}

# --- starting them

run_garage() {
	on "$1" sh -s "$net.1$1" "$config" "${SNAPSHOT:-10min}" "$garage_image" <<-'EOS'
		mkdir -p /data/garage
		cat >/etc/garage.toml <<-TOML
			metadata_dir = "/data/garage/meta"
			data_dir = "/data/garage/data"
			db_engine = "lmdb"
			metadata_auto_snapshot_interval = "$3"
			$([ "$2" = plain ] || printf 'metadata_fsync = true\ndata_fsync = true')
			replication_factor = 3
			rpc_secret = "$(printf '%064d' 7)"
			rpc_bind_addr = "$1:3901"
			rpc_public_addr = "$1:3901"
			[s3_api]
			s3_region = "garage"
			api_bind_addr = "$1:3900"
			[admin]
			api_bind_addr = "$1:3903"
		TOML
		docker run -d --name engine --network host --restart always -v /data/garage:/data/garage \
			-v /etc/garage.toml:/etc/garage.toml:ro "$4" /garage server >/dev/null
	EOS
}

run_seaweedfs() {
	local peers
	peers="$(for n in 1 2 3; do printf '%s.1%s:9333 ' "$net" "$n"; done | xargs | tr ' ' ,)"
	on "$1" sh -s "$net.1$1" "$config" "$peers" "$1" "$AWS_ACCESS_KEY_ID" "$AWS_SECRET_ACCESS_KEY" "$seaweedfs_image" <<-'EOS'
		mkdir -p /data/seaweedfs/store /etc/seaweedfs
		store=leveldb2
		[ "$2" = plain ] || store=leveldb3
		printf '[%s]\nenabled = true\ndir = "/data/seaweedfs/index"\n' $store >/etc/seaweedfs/filer.toml
		cat >/etc/seaweedfs/s3.json <<-JSON
			{"identities": [{"name": "bed", "actions": ["Admin", "Read", "Write", "List", "Tagging"],
			  "credentials": [{"accessKey": "$5", "secretKey": "$6"}]}]}
		JSON
		docker run -d --name engine --network host --restart always -v /data/seaweedfs:/data/seaweedfs \
			-v /etc/seaweedfs:/etc/seaweedfs:ro --entrypoint weed "$7" -logtostderr=true server \
			-ip="$1" -ip.bind="$1" -dir=/data/seaweedfs/store -dataCenter="site$4" -master.peers="$3" \
			-master.defaultReplication=200 -master.volumeSizeLimitMB=64 -volume.max=0 \
			-filer -s3 -s3.config=/etc/seaweedfs/s3.json >/dev/null
	EOS
}

volume_servers() { # how many SeaweedFS's master sees; its volume.list leaves out empty ones
	curl -sfL -m 3 "http://$net.11:9333/dir/status" | grep -o '"Url":"[^"]*:8080"' | sort -u | wc -l
}

healthy() { # healthy: every node is there and takes an object
	local n
	case "$engine" in
	garage)
		for n in $nodes; do
			curl -sf -m 3 "http://$net.1$n:3903/health" | grep -q 'fully operational' || return 1
		done
		;;
	*)
		[ "$(volume_servers)" = "$(wc -w <<<"$nodes")" ] || return 1
		;;
	esac
	for n in $nodes; do
		"$work/objects" put -s3 "$(url "$n")" -list - -count 1 -timeout 5s >/dev/null 2>&1 || return 1
	done
}

wait_healthy() { # wait_healthy SECONDS: or until one keeps stopping
	local end=$((SECONDS + $1))
	until healthy; do
		[ $SECONDS -lt $end ] && [ -z "$(broken_nodes)" ] || return 1
		sleep 1
	done
}

up() {
	engine="${1:-}" config="${2:-plain}"
	[[ "$engine" =~ ^(garage|seaweedfs)$ && "$config" =~ ^(plain|safe)$ ]] || die "up takes garage or seaweedfs, then plain or safe"
	(cd "$here" && CGO_ENABLED=0 go build -o "$work/objects" ./objects)
	echo "$engine $config" >"$work/engine"
	rm -rf "$work"/lists/*
	each "run_$engine"
	local n id peers="" end=$((SECONDS + 60))
	if [ "$engine" = garage ]; then
		for n in $nodes; do
			until id="$(tool "$n" node id -q 2>/dev/null)"; do [ $SECONDS -lt $end ] || die "node $n doesn't start"; sleep 0.5; done
			[ "$n" = 1 ] || tool 1 node connect "$id" >/dev/null
			tool 1 layout assign "${id%%@*}" -z "site$n" -c 1G >/dev/null
			peers+="\"$id\", "
		done
		tool 1 layout apply --version 1 >/dev/null
		tool 1 key import --yes "$AWS_ACCESS_KEY_ID" "$AWS_SECRET_ACCESS_KEY" -n bed >/dev/null
		tool 1 bucket create files >/dev/null
		tool 1 bucket allow files --read --write --owner --key bed >/dev/null
		# A power cut can empty the list of nodes that Garage keeps itself
		know_each_other() {
			on "$1" sh -c 'sed -i "1i bootstrap_peers = [$1]" /etc/garage.toml && docker restart engine >/dev/null' sh "$peers"
		}
		each know_each_other
	else
		until [ "$(volume_servers)" = "$(wc -w <<<"$nodes")" ]; do
			[ $SECONDS -lt $end ] || die "the nodes don't find each other"
			sleep 1
		done
		until tool 1 s3.bucket.create -name files 2>&1 | grep -q 'created bucket'; do
			[ $SECONDS -lt $end ] || die "no bucket"
			sleep 1
		done
		if [ "$config" = safe ]; then
			tool 1 fs.configure -locationPrefix=/buckets/ -fsync -filerCopies=2 -apply >/dev/null
			tool 1 s3.bucket.filer -bucket=files -filer="$net.11:8888" >"$work/logs/owner" 2>&1
		fi
	fi
	wait_healthy 60 || die "$engine doesn't become healthy"
	# Neither engine makes sure of the files it only writes once. Garage's
	# node_key was empty after a power cut in a node's first half minute
	# Objects that were there long before the power goes: they must survive
	# whatever the settings are
	"$work/objects" put -s3 "$(url 1)" -list "$work/lists/old" -prefix old -count 300 -max 100000 2>"$work/logs/old" || die "can't write the first objects"
	each settle
	say "$engine ($config) is up"
}

settle() { on "$1" sync; }

down() {
	remove() { on "$1" sh -c 'docker rm -f engine >/dev/null 2>&1; rm -rf /data/garage /data/seaweedfs; sync'; }
	each remove
	rm -f "$work/engine"
}

# --- checking and repairing

check_lists() { # check_lists LIST...: through each node; what is wrong goes to $work/wrong.N
	cat "$@" >"$work/list"
	rm -f "$work"/wrong.*
	through() { "$work/objects" check -s3 "$(url "$1")" -list "$work/list" -parallel 64 -give-up 0 -timeout 6s >"$work/wrong.$1" 2>"$work/checked.$1" || true; }
	each through
	cat "$work"/wrong.* | wc -l
}

count() { cat "$work"/wrong.* | grep -c "  $1" || true; }
old() { cat "$work"/wrong.* | sed -n '/^old\//p' | cut -d' ' -f1 | sort -u | wc -l; } # of the 300
gone_everywhere() { # objects that no node can give
	cat "$work"/wrong.* | cut -d' ' -f1 | sort | uniq -c | awk -v n="$(wc -w <<<"$nodes")" '$1 == n' | wc -l
}

repair() {
	# To see what an engine does by itself
	[ "${REPAIR:-yes}" = yes ] || { sleep 30; return; }
	if [ "$engine" = garage ]; then
		# Not "repair blocks": on a node that has forgotten its objects, that
		# deletes their data, and a snapshot can't bring them back after it
		tool 1 repair -a --yes tables >/dev/null || say "the repair didn't start on every node"
	else
		local SHELL_TIME=60
		tool 1 volume.fix.replication -apply >"$work/logs/repair" 2>&1 || true
		tool 1 volume.check.disk -apply >>"$work/logs/repair" 2>&1 || true
	fi
	sleep 10
}

# A Garage node that doesn't start again gets its newest metadata snapshot, or
# none and then everything from the others, as its documentation says.
restore_garage() { # restore_garage N: says what it used
	on "$1" sh -s <<-'EOS'
		cd /data/garage/meta
		docker stop -t 5 engine >/dev/null
		[ -s node_key ] || { echo "nothing, its node_key is empty"; exit; }
		mv db.lmdb "broken-$(date +%s)"
		snapshot="$(for s in $(ls -r snapshots 2>/dev/null); do [ -e "tried-$s" ] || { echo "$s"; break; }; done)"
		if [ -n "$snapshot" ]; then
			# The documentation says to copy the directory to db.lmdb. Since the
			# file in it is db.lmdb and not data.mdb, that starts empty
			mkdir db.lmdb
			cp "snapshots/$snapshot/db.lmdb" db.lmdb/data.mdb
			touch "tried-$snapshot"
			echo "snapshot $snapshot"
		else
			echo "an empty start"
		fi
		docker start engine >/dev/null
	EOS
}

broken_nodes() { # those whose engine keeps stopping
	local n
	for n in $nodes; do
		[ "$(on "$n" docker inspect -f '{{if ge .RestartCount 3}}restarts{{end}}' engine </dev/null)" != restarts ] || echo "$n"
	done
}

# --- rounds

rounds() {
	local total="${1:-}" kind="${2:-}" round n victims waiting confirmed refused first after key began back broken note r
	[[ "$total" =~ ^[0-9]+$ && "$kind" =~ ^(one|two|all|kill)$ ]] || die "rounds takes a count, and one, two, all or kill"
	[ -n "${engine:-}" ] || die "no engine is up"
	[ -e "$work/rounds.tsv" ] ||
		printf 'engine\tconfig\tround\tkind\tnodes\tconfirmed\trefused\tback_s\twrong_first\twrong_after\tgone_everywhere\told_gone\tnote\n' >"$work/rounds.tsv"
	for r in $(seq "$total"); do
		round="$(($(wc -l <"$work/rounds.tsv")))"
		case "$kind" in
		one | kill) victims="$((round % 3 + 1))" ;;
		two) victims="$((round % 3 + 1)) $(((round + 1) % 3 + 1))" ;;
		all) victims="$nodes" ;;
		esac
		victims="$(echo $victims)"
		note=""
		waiting=()
		rm -f "$work/lists/$round"-* # of a round that was broken off
		# The automatic one comes 5 minutes after a start at the earliest, and
		# no round lasts that long. This is the same one, by hand
		if [ "$engine" = garage ]; then
			tool 1 meta snapshot --all >"$work/logs/$round-snapshot" 2>&1 || note="no snapshot on every node;"
			each settle # Garage doesn't; the kernel does within half a minute
		fi
		for n in $nodes; do
			# Small ones are about the index, larger ones about the data
			"$work/objects" put -s3 "$(url "$n")" -list "$work/lists/$round-$n-small" -for 12s -timeout 5s -parallel 4 \
				-min 100 -max 8000 2>"$work/logs/$round-put-$n-small" & waiting+=($!)
			"$work/objects" put -s3 "$(url "$n")" -list "$work/lists/$round-$n-large" -for 12s -timeout 5s -parallel 1 \
				-min 50000 -max 300000 2>"$work/logs/$round-put-$n-large" & waiting+=($!)
		done
		sleep "$((4 + RANDOM % 5)).$((RANDOM % 10))"
		if [ "$kind" = kill ]; then bed kill $victims; else bed cut $victims; fi
		for n in "${waiting[@]}"; do wait "$n" || true; done
		confirmed="$(cat "$work/lists/$round"-* | wc -l)"
		refused="$(cat "$work/logs/$round"-put-* | grep -c 'not confirmed: ' || true)"
		bed start $victims
		began=$SECONDS
		if ! wait_healthy 45; then
			for n in $victims; do on "$n" docker logs --tail 60 engine </dev/null >"$work/logs/$round-engine-$n" 2>&1 || true; done
			broken="$(echo $(broken_nodes))"
			note+="not healthy, stopping again and again: ${broken:-none};"
			for n in $broken; do note+=" node $n: exit $(on "$n" docker inspect -f '{{.State.ExitCode}}' engine </dev/null) $(grep -aA1 'panicked at' "$work/logs/$round-engine-$n" | tail -1 | cut -c1-120 || true);"; done
			if [ "$engine" = garage ]; then
				for n in $broken; do note+=" node $n got $(restore_garage "$n");"; done
				for _ in 1 2; do
					! wait_healthy 45 || break
					for n in $(broken_nodes); do note+=" then node $n got $(restore_garage "$n");"; done
				done
				repair
			fi
			wait_healthy 60 || note+=" still not healthy;"
		fi
		back=$((SECONDS - began))
		first="$(check_lists "$work/lists/old" "$work/lists/$round"-*)"
		after=$first
		if [ "$first" != 0 ]; then
			for n in $nodes; do sed "s/^/node $n: /" "$work/wrong.$n"; done >"$work/logs/$round-wrong-first"
			if [ "$engine" = seaweedfs ]; then # does the index know the first lost one?
				key="$(cat "$work"/wrong.* | head -1 | cut -d' ' -f1)"
				for n in $nodes; do
					echo "node $n, index: $(curl -s -m 5 "http://$net.1$n:8888/buckets/files/$key?metadata=true" | tr -d '\n ' | cut -c1-600)"
					tool "$n" volume.list 2>/dev/null | grep -c 'ReadOnly:true' || true
				done >"$work/logs/$round-index" 2>&1
			fi
			repair
			after="$(check_lists "$work/lists/old" "$work/lists/$round"-*)"
			if [ "$after" != 0 ] && [ "$engine" = garage ] && [[ "$note" != *" got "* ]]; then
				# They can also all start, and have forgotten
				note+=" $after wrong after the repair, $(old) old objects, so all of them go back:"
				for n in $victims; do note+=" node $n got $(restore_garage "$n");"; done
				wait_healthy 45 || note+=" still not healthy;"
				repair
				after="$(check_lists "$work/lists/old" "$work/lists/$round"-*)"
			fi
			[ "$after" = 0 ] || {
				for n in $nodes; do sed "s/^/round $round through node $n: /" "$work/wrong.$n"; done >>"$work/lost"
				note+=" $(count missing) missing, $(count changed) changed, $(count unreadable) unreadable;"
			}
		fi
		printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$engine" "$config" "$round" "$kind" "$victims" "$confirmed" \
			"$refused" "$back" "$first" "$after" "$(gone_everywhere)" "$(old)" "$note" | tee -a "$work/rounds.tsv"
		if [ "$after" != 0 ]; then # what comes next must not find this damage
			"$0" down
			"$0" up "$engine" "$config"
		fi
	done
}

# --- a full disk, and lost metadata

write() { # write NAME SECONDS [NODES]: small and larger objects through every node
	local n size waiting=() on="${3:-$nodes}"
	rm -f "$work/logs/$1-put-"*
	set -- "$1-$(date +%s)" "$2"
	for n in $on; do
		for size in "small 4 100 8000" "large 1 50000 300000"; do
			set -- "$1" "$2" $size
			"$work/objects" put -s3 "$(url "$n")" -list "$work/lists/$1-$n-$3" -for "$2s" -timeout 5s -parallel "$4" \
				-min "$5" -max "$6" 2>"$work/logs/$1-put-$n-$3" & waiting+=($!)
		done
	done
	for n in "${waiting[@]}"; do wait "$n" || true; done
	for n in $on; do
		touch "$work/lists/$1-$n-small" "$work/lists/$1-$n-large"
		echo "  $1, through node $n: $(cat "$work/lists/$1-$n"-* | wc -l) confirmed, $(cat "$work/logs/$1-put-$n"-* | grep -c 'not confirmed: ' || true) refused"
	done
	grep -h 'not confirmed: ' "$work/logs/$1-put-"* | sed -E 's/.*not confirmed: [^ ]+ //; s/"http[^"]*"//; s/<Resource.*//' | cut -c1-160 |
		sort | uniq -c | sort -rn | head -3 || true
}

all_good() { # all_good WHAT: every object of this bed, through every node
	local wrong
	wrong="$(check_lists "$work"/lists/*)"
	echo "  $1: $wrong wrong ($(count missing) missing, $(count changed) changed, $(count unreadable) unreadable), $(gone_everywhere) gone everywhere, of $(wc -l <"$work/list") objects"
	[ "$wrong" = 0 ]
}

gone() {
	write before 5
	bed kill 2
	echo "node 2 is gone"
	write without-it "${GONE:-20}" "$(echo ${nodes/2/})"
	"$work/objects" check -s3 "$(url 1)" -list <(cat "$work"/lists/*) -parallel 16 -timeout 10s 2>&1 | tail -2 | sed 's/^/  without it, through node 1: /' || true
	bed start 2
	local began=$SECONDS
	wait_healthy 90 && echo "  healthy $((SECONDS - began)) s after it is back" || echo "  not healthy 90 s after it is back"
	all_good "with node 2 again" || { repair; all_good "after the repair" || true; }
}

kept() { # how much each node has: after a loss, the copies must come back
	local n
	for n in $nodes; do
		echo "  node $n has $(on "$n" sh -c 'du -sm /data/garage/data /data/seaweedfs/store 2>/dev/null | cut -f1' </dev/null) MB of objects"
	done
}

restarts() { on "$1" docker inspect -f '{{.RestartCount}} restarts, {{.State.Status}}' engine </dev/null; }

full() {
	local n which
	case "${1:-}" in one) which=2 ;; all) which="$nodes" ;; *) die "full takes one or all" ;; esac
	write before 5
	for n in $which; do bed fill "$n" >/dev/null; done
	echo "full: node(s) $(echo $which)"
	write while-full 15
	all_good "while full" || true
	for n in $nodes; do echo "  node $n: $(restarts "$n")"; done
	for n in $which; do bed unfill "$n"; done
	began=$SECONDS
	wait_healthy 90 && echo "  healthy $((SECONDS - began)) s after there is room" || echo "  not healthy 90 s after there is room"
	write after 5
	all_good "with room again" || { repair; all_good "after the repair" || true; }
}

lose() {
	local n which began
	case "${1:-}" in one) which="${NODE:-2}" ;; all) which="$nodes" ;; *) die "lose takes one or all" ;; esac
	[[ "${2:-}" =~ ^(index|everything)$ ]] || die "lose what: index or everything?"
	write before 5
	if [ "$engine" = garage ]; then tool 1 meta snapshot --all >/dev/null; else save_index; fi
	write since-the-copy 5
	for n in $which; do
		on "$n" sh -s "$engine" "$2" <<-'EOS'
			docker stop -t 20 engine >/dev/null
			case "$1 $2" in
			"garage index") rm -rf /data/garage/meta/db.lmdb ;;
			# What makes it this node stays: a new disk gets those from a copy
			"garage everything") cd /data/garage/meta && rm -rf db.lmdb snapshots data_layout ../data/* ;;
			"seaweedfs index") rm -rf /data/seaweedfs/index ;;
			"seaweedfs everything") rm -rf /data/seaweedfs/index /data/seaweedfs/store/* ;;
			esac
		EOS
	done
	echo "lost: $2 of node(s) $(echo $which)"
	for n in $which; do on "$n" docker start engine </dev/null >/dev/null; done
	began=$SECONDS
	if ! wait_healthy 60; then echo "  not healthy after 60 s"; else echo "  healthy after $((SECONDS - began)) s"; fi
	[ "$2" = index ] || kept
	all_good "before any repair" && [ "$2" = index ] && return
	if [ "$1" = all ]; then
		if [ "$engine" = garage ]; then
			for n in $nodes; do echo "  node $n got $(restore_garage "$n")"; done
			wait_healthy 60 || true
		else
			load_index
		fi
		all_good "with the copy of the index" && return
	fi
	repair
	[ "$engine" != garage ] || tool 1 repair -a --yes blocks >/dev/null || true
	sleep 20
	all_good "after the repair, $((SECONDS - began)) s since the start" || true
	kept
}

# SeaweedFS's copy of its index: the whole of it, as a file outside the engine
save_index() {
	tool 1 fs.meta.save -o /data/seaweedfs/index.copy / >"$work/logs/save" 2>&1
	on 1 cat /data/seaweedfs/index.copy </dev/null >"$work/index.copy"
	echo "  a copy of the index: $(wc -c <"$work/index.copy") bytes"
}
load_index() {
	SHELL_TIME=60 tool 1 fs.meta.load /data/seaweedfs/index.copy >"$work/logs/load" 2>&1 || true
	tail -2 "$work/logs/load" | cut -c1-200
	sleep 5
}

memory() {
	local n
	for n in $nodes; do
		# What the process itself holds; the rest of what Docker counts is cache
		on "$n" sh -c 'pid=$(docker inspect -f "{{.State.Pid}}" engine)
			awk "/^(VmHWM|VmRSS|RssAnon|RssFile)/ {printf \"%s %d MB  \", \$1, \$2 / 1024} END {print \"\"}" /proc/$pid/status
			free -m | sed -n 2p; df -h /data | tail -1' </dev/null | sed "s/^/n$n  /"
	done
}

command="${1:-}"
[ $# = 0 ] || shift
case "$command" in
up | rounds | repair | memory | gone | full | lose | down) "$command" "$@" ;;
tool) tool "$@" </dev/null ;;
check)
	wrong="$(check_lists "$work"/lists/*)"
	cat "$work"/checked.* >&2
	[ "$wrong" = 0 ] || { sort "$work"/wrong.* | head -20; die "$wrong answers were wrong, $(gone_everywhere) objects are gone everywhere"; }
	;;
*)
	sed -n '/^# *engines.sh up/,/^set/{/^set/d;s/^# \{0,1\}//;p}' "$0"
	exit 2
	;;
esac
