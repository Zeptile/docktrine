#!/usr/bin/env bash
# Garage or SeaweedFS on a test bed that is up (bed.sh up), with three copies,
# rounds of power cuts while objects are written, and changes while it is in use.
#
#   engines.sh up garage|seaweedfs [plain|safe] [N...]  # plain: as it comes; on all nodes
#   engines.sh rounds COUNT one|two|all|kill      # which nodes lose power
#   engines.sh check                              # every object, through every node
#   engines.sh repair                             # the engine's own repairs
#   engines.sh memory
#   engines.sh gone                               # node 2 vanishes, and GONE (20) s without it
#   engines.sh full one|all                       # no room left, while objects are written
#   engines.sh lose one|all index|everything      # its metadata, or the whole disk
#   engines.sh stock MB                           # more objects, of 1 MB, to move around
#   engines.sh speed [N]                          # writing and reading through node N (1)
#   engines.sh busy COMMAND...                    # one of these, while objects are written and read:
#   engines.sh   grow N                           #   node N joins
#   engines.sh   drain N                          #   its copies go to the others, and it leaves
#   engines.sh   upgrade IMAGE [together]         #   another version, a node at a time or all at once
#   engines.sh moved                              # wait until Garage has moved everything
#   engines.sh limits                             # what its S3 has, and what it refuses
#   engines.sh tool N ARGUMENTS...                # garage ..., or a weed shell command
#   engines.sh down                               # the engine and its data
#
# safe is each engine with what it has against power cuts:
#   garage     metadata_fsync and data_fsync
#   seaweedfs  an fsync for every write, and the file index (leveldb3) with an
#              owner for the bucket and two copies to wait for
# Each node is a site of its own, or SITES="1 2 3 3": that of node 1, 2...
# SeaweedFS has its masters on MASTERS="1 2 3"; `upgrade` to the same version
# with others moves them. OWNER=no leaves out the bucket's owner, which versions
# before 4.60 don't have.
# FAST=yes has Garage move copies as fast as it can, in place of its careful
# default. MOVE (600) is how many seconds a move may take.
# GATEWAY=yes drains a Garage node that goes on serving clients.
# MAINTENANCE=no drains a SeaweedFS node that still takes new volumes.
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
room() { # beds grow on this machine's disk, and a full one stops more than the test
	local free
	free="$(docker run --rm -v "$PREFIX-n$(first):/bed:ro" --entrypoint df "$(docker inspect -f '{{.Config.Image}}' "$PREFIX-n$(first)")" -Pm /bed | awk 'END {print $4}')"
	[ "$free" -ge 10000 ] || die "only $free MB free on this machine: take a bed down (bed.sh down) and up again"
}
each() { # each FUNCTION: for all nodes at the same time
	local n waiting=() failed=0
	for n in $nodes; do "$1" "$n" </dev/null & waiting+=($!); done
	for n in "${waiting[@]}"; do wait "$n" || failed=1; done
	return $failed
}

bed_nodes="$(docker ps -a --filter "label=docktrine.storage-bed=$PREFIX" --format '{{.Label "docktrine.storage-bed.node"}}' | sort -n)"
[ -n "$bed_nodes" ] || die "$PREFIX isn't up: bed.sh up vms 3"
mkdir -p "$work/lists" "$work/logs"
if [ -e "$work/engine" ]; then read -r engine config <"$work/engine"; fi
nodes="$(cat "$work/nodes" 2>/dev/null || echo "$bed_nodes")" # those with the engine
first() { echo "${nodes%%[[:space:]]*}"; }
site() { local sites=(${SITES:-1 2 3 4 5}); echo "site${sites[$(($1 - 1))]}"; }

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

# The image now, for a node that joins later
image() { cat "$work/image"; }

run_garage() {
	on "$1" sh -s "$net.1$1" "$config" "${SNAPSHOT:-10min}" "$(image)" "$(cat "$work/peers" 2>/dev/null || true)" <<-'EOS'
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
			admin_token = "bed"
		TOML
		[ -z "$5" ] || sed -i "1i bootstrap_peers = [$5]" /etc/garage.toml
		docker run -d --name engine --network host --restart always -v /data/garage:/data/garage \
			-v /etc/garage.toml:/etc/garage.toml:ro "$4" /garage server >/dev/null
	EOS
}

run_seaweedfs() {
	local peers master=true
	[[ " ${MASTERS:-1 2 3} " == *" $1 "* ]] || master=false
	peers="$(for n in ${MASTERS:-1 2 3}; do printf '%s.1%s:9333 ' "$net" "$n"; done | xargs | tr ' ' ,)"
	on "$1" sh -s "$net.1$1" "$config" "$peers" "$1" "$AWS_ACCESS_KEY_ID" "$AWS_SECRET_ACCESS_KEY" "$(image)" "$(site "$1")" "$master" <<-'EOS'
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
			-ip="$1" -ip.bind="$1" -dir=/data/seaweedfs/store -dataCenter="$8" -master="$9" -master.peers="$3" \
			-master.defaultReplication=200 -master.volumeSizeLimitMB=64 -volume.max=0 \
			-filer -s3 -s3.config=/etc/seaweedfs/s3.json >/dev/null
	EOS
}

volume_servers() { # how many SeaweedFS's master sees; its volume.list leaves out empty ones
	local n
	for n in ${MASTERS:-1 2 3}; do curl -sfL -m 3 "http://$net.1$n:9333/dir/status" && break; done | grep -o '"Url":"[^"]*:8080"' | sort -u | wc -l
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
	rm -f "$work/peers"
	echo "$engine $config" >"$work/engine"
	rm -rf "$work"/lists/*
	shift $(($# < 2 ? $# : 2))
	nodes="$(printf '%s\n' ${*:-$bed_nodes})"
	echo "$nodes" >"$work/nodes"
	local image="${engine}_image"
	echo "${!image}" >"$work/image"
	each "run_$engine"
	local n id peers="" end=$((SECONDS + 60))
	if [ "$engine" = garage ]; then
		for n in $nodes; do
			until id="$(tool "$n" node id -q 2>/dev/null)"; do [ $SECONDS -lt $end ] || die "node $n doesn't start"; sleep 0.5; done
			[ "$n" = 1 ] || tool 1 node connect "$id" >/dev/null
			tool 1 layout assign "${id%%@*}" -z "$(site "$n")" -c "${CAPACITY:-1G}" >/dev/null
			peers+="\"$id\", "
		done
		tool 1 layout apply --version 1 >/dev/null
		tool 1 key import --yes "$AWS_ACCESS_KEY_ID" "$AWS_SECRET_ACCESS_KEY" -n bed >/dev/null
		tool 1 bucket create files >/dev/null
		tool 1 bucket allow files --read --write --owner --key bed >/dev/null
		# A power cut can empty the list of nodes that Garage keeps itself
		echo "$peers" >"$work/peers"
		know_each_other() {
			know_peers "$1" && on "$1" docker restart engine >/dev/null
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
			local copies=-filerCopies=2
			[ "${OWNER:-yes}" = yes ] || copies=
			tool 1 fs.configure -locationPrefix=/buckets/ -fsync $copies -apply >/dev/null
			[ -z "$copies" ] || tool 1 s3.bucket.filer -bucket=files -filer="$net.11:8888" >"$work/logs/owner" 2>&1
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

know_peers() { # know_peers N: Garage's other nodes, in its configuration
	on "$1" sh -c 'sed -i "/^bootstrap_peers/d; 1i bootstrap_peers = [$1]" /etc/garage.toml' sh "$(cat "$work/peers")"
}

settle() { on "$1" sync; }

down() {
	remove() { on "$1" sh -c 'docker rm -f engine >/dev/null 2>&1; rm -rf /data/garage /data/seaweedfs; sync'; }
	nodes="$bed_nodes"
	each remove
	rm -f "$work/engine" "$work/nodes" "$work/image" "$work/peers"
}

# --- checking and repairing

check_lists() { # check_lists LIST...: through each node; what is wrong goes to $work/wrong.N
	cat "$@" >"$work/list"
	rm -f "$work"/wrong.* "$work"/checked.*
	through() { "$work/objects" check -s3 "$(url "$1")" -list "$work/list" ${CHECK:--parallel 64 -timeout 6s} -give-up 0 >"$work/wrong.$1" 2>"$work/checked.$1" || true; }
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
		tool "$(first)" repair -a --yes tables >/dev/null || say "the repair didn't start on every node"
	else
		local SHELL_TIME=60
		tool "$(first)" volume.fix.replication -apply >"$work/logs/repair" 2>&1 || true
		tool "$(first)" volume.check.disk -apply >>"$work/logs/repair" 2>&1 || true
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

# --- changes, while in use

stock() {
	[[ "${1:-}" =~ ^[0-9]+$ ]] || die "stock takes a number of MB"
	room
	"$work/objects" put -s3 "$(url "$(first)")" -list "$work/lists/stock" -count "$1" -min 1000000 -max 1000000
}

speed() {
	local n="${1:-$(first)}" size list="$work/speed"
	for size in "small 8 1000 8000" "medium 8 300000 300000" "large 2 20000000 20000000"; do
		set -- $size
		rm -f "$list"
		echo "  $1, writing: $("$work/objects" put -s3 "$(url "$n")" -list "$list" -for 8s -timeout 120s -parallel "$2" -min "$3" -max "$4" 2>&1 | tail -1)"
		[ -s "$list" ] || continue
		cat "$list" >>"$work/lists/speed"
		local began lines
		lines="$(head -300 "$list" | wc -l)"
		began="$(date +%s%N)"
		"$work/objects" check -s3 "$(url "$n")" -list <(head -300 "$list") -parallel "$2" -timeout 60s >/dev/null 2>"$work/speed.log" || cat "$work/speed.log"
		echo "  $1, reading: $lines in $((($(date +%s%N) - began) / 1000000)) ms"
	done
}

# Steady light use, about 11 objects a second through each node
busy() { # busy COMMAND...: through every node there is now, and what clients noticed
	[ -n "${engine:-}" ] || die "no engine is up"
	room
	local stamp n size parallel min max writers=() on="$nodes" began=$SECONDS reader
	stamp="busy-$(date +%s)"
	for n in $on; do
		for size in "small 2 100 8000" "large 1 50000 300000"; do
			read -r size parallel min max <<<"$size"
			"$work/objects" put -s3 "$(url "$n")" -list "$work/lists/$stamp-$n-$size" -for 1h -timeout 60s -pause "${PAUSE:-250ms}" \
				-parallel "$parallel" -min "$min" -max "$max" 2>"$work/logs/$stamp-$n-$size" &
			writers+=($!)
		done
	done
	cat "$work/lists/old" "$work/lists/stock" 2>/dev/null >"$work/reading" || true
	rm -f "$work/stop"
	# Nothing may go on writing or reading when this breaks off
	trap 'touch "$work/stop"; kill $(jobs -p) 2>/dev/null || true' EXIT
	# Older objects, over and over, through each node in turn
	(while [ ! -e "$work/stop" ]; do
		for n in $on; do
			"$work/objects" check -s3 "$(url "$n")" -list "$work/reading" -parallel 2 -give-up 0 -timeout 60s 2>>"$work/logs/$stamp-read" |
				sed "s/^/$(date +%T) node $n: /" >>"$work/logs/$stamp-read-wrong" || true
			[ ! -e "$work/stop" ] || break
		done
	done) &
	reader=$!
	sleep 3
	local result=0
	"$@" || result=$?
	sleep 3
	kill "${writers[@]}" 2>/dev/null || true
	for n in "${writers[@]}"; do wait "$n" || true; done
	touch "$work/stop"
	wait $reader || true
	echo "  $((SECONDS - began)) s in all. Clients writing through:"
	for n in $on; do
		for size in small large; do
			echo "    node $n, $size: $(grep ' written (' "$work/logs/$stamp-$n-$size")"
		done
	done
	grep -h 'not confirmed: ' "$work/logs/$stamp-"* | sed -E 's/.*not confirmed: [^ ]+ //; s/"http[^"]*"//; s/<Resource.*//; s/:[0-9]{5}->/->/' | cut -c1-170 |
		sort | uniq -c | sort -rn | head -8 || true
	echo "  older objects read: $(awk '{n += $1; good += $3} END {print n + 0 ", good " good + 0}' "$work/logs/$stamp-read")"
	cut -d' ' -f2- "$work/logs/$stamp-read-wrong" | sed -E 's/^(node [0-9]+): [^ ]+ +/\1 /; s/"http[^"]*"//; s/:[0-9]{5}->/->/' | cut -c1-150 | sort | uniq -c | sort -rn | head -4
	nodes="$(cat "$work/nodes")"
	all_good "everything, after it" || { repair; all_good "after the repair" || true; }
	kept
	return $result
}

blocks() { # blocks N: what Garage has on the node
	on "$1" sh -c 'cd /data/garage/data && find . -type f' </dev/null | sed -nE 's#.*/([0-9a-f]{64})(\.zst)?$#\1#p'
}

have_blocks() { blocks "$1" >"$work/blocks.$1"; }

layouts() { # those in use: an old one goes once every node has the metadata of the new
	curl -s -m 5 -H 'Authorization: Bearer bed' "http://$net.1$(first):3903/v2/GetClusterLayoutHistory" |
		jq -r '[.versions[] | select(.status != "Historical") | .version] | join(",")'
}

# Garage doesn't say when the objects are where a new layout wants them, only
# when the metadata is. So look at the blocks there were before the change:
# each must have three copies, and each node as many of the 256 partitions (the
# first two letters of a block's name) as the layout gives it. Three copies
# alone also fits when nothing has moved yet. Says how many have too few, and
# how many copies are where they shouldn't be.
misplaced() {
	local n id
	curl -s -m 5 -H 'Authorization: Bearer bed' "http://$net.1$(first):3903/v2/GetClusterLayout" |
		jq -r '.roles[] | "\(.id) \(.storedPartitions // 0)"' >"$work/partitions"
	for n in $nodes; do
		id="$(on "$n" docker exec -e RUST_LOG=error engine /garage node id -q </dev/null)"
		echo "node $n $(awk -v id="${id%%@*}" '$1 == id {print $2; found = 1} END {if (!found) print 0}' "$work/partitions")"
	done >"$work/wanted"
	for n in $nodes; do sed "s/$/ $n/" "$work/blocks.$n"; done | awk '
		FILENAME != last {file++; last = FILENAME}
		file == 1 {block[$1]; if (!(substr($1, 1, 2) in used)) {used[substr($1, 1, 2)]; parts++}; next}
		file == 2 {want[$2] = $3; next}
		$1 in block {
			if (want[$2] > 0) copies[$1]++; else stray++
			n[$2, substr($1, 1, 2)]++
		}
		END {
			for (b in block) {if (copies[b] < 3) few++; if (copies[b] > 3) stray++}
			for (w in want) if (want[w] > 0) { # its smallest partitions past what the layout gives it
				held = 0
				for (u in used) if (n[w, u]) held++
				if (held < want[w] - (256 - parts)) few++
				for (; held > want[w]; held--) {
					least = ""
					for (u in used) if (n[w, u] && (least == "" || n[w, u] < n[w, least])) least = u
					stray += n[w, least]; n[w, least] = 0
				}
			}
			print few + 0, stray + 0
		}' "$work/blocks.before" "$work/wanted" -
}

moved() {
	local began=$SECONDS one="" few stray total
	while [ $((SECONDS - began)) -lt "${MOVE:-600}" ]; do
		if [ -z "$one" ] && [[ "$(layouts)" =~ ^[0-9]+$ ]]; then
			one=$((SECONDS - began))
			echo "  the metadata has moved after $one s"
		fi
		each have_blocks
		read -r few stray < <(misplaced)
		total="$(wc -l <"$work/blocks.before")"
		# A few surplus copies can stay for good, until `repair blocks`
		[ -z "$one" ] || [ "$few" != 0 ] || [ $((stray * 1000)) -gt "$total" ] || {
			echo "  the copies are where they belong after $((SECONDS - began)) s, of $total blocks; $stray surplus copies stay behind"
			return
		}
		sleep 1
	done
	echo "  not finished after ${MOVE:-600} s: layouts $(layouts), of $total blocks $few have too few copies and $stray are where they should not be"
	return 1
}

blocks_before() { local n; for n in $nodes; do blocks "$n"; done | sort -u >"$work/blocks.before"; }

fast() {
	tool "$(first)" worker set -a resync-worker-count 8 >/dev/null
	tool "$(first)" worker set -a resync-tranquility 0 >/dev/null
}

apply_layout() {
	local version
	blocks_before
	[ "${FAST:-no}" = no ] || fast
	version="$(curl -s -H 'Authorization: Bearer bed' "http://$net.1$(first):3903/v2/GetClusterLayout" | jq .version)"
	tool "$(first)" layout apply --version $((version + 1)) >"$work/logs/layout-$((version + 1))"
	grep -E 'need to be transferred|Usable capacity /|Effective' "$work/logs/layout-$((version + 1))" | sed 's/^/  /'
}

grow() {
	local n="${1:-}" id began=$SECONDS
	grep -qx "$n" <<<"$bed_nodes" && ! grep -qx "$n" <<<"$nodes" || die "grow takes a node of the bed without the engine"
	"run_$engine" "$n"
	if [ "$engine" = garage ]; then
		until id="$(tool "$n" node id -q 2>/dev/null)"; do [ $((SECONDS - began)) -lt 60 ] || die "node $n doesn't start"; sleep 0.5; done
		echo "$(cat "$work/peers")\"$id\", " >"$work/peers"
		tool "$(first)" node connect "$id" >/dev/null
		tool "$(first)" layout assign "${id%%@*}" -z "$(site "$n")" -c "${CAPACITY:-1G}" >/dev/null
		apply_layout
		nodes+=$'\n'"$n"
		echo "$nodes" >"$work/nodes"
		moved
	else
		nodes+=$'\n'"$n"
		echo "$nodes" >"$work/nodes"
		until [ "$(volume_servers)" = "$(wc -w <<<"$nodes")" ]; do [ $((SECONDS - began)) -lt 60 ] || die "node $n doesn't join"; sleep 1; done
		echo "  it joined after $((SECONDS - began)) s"
		SHELL_TIME="${MOVE:-600}" tool "$(first)" volume.balance -apply >"$work/logs/balance" 2>&1 || true
		echo "  balanced after $((SECONDS - began)) s: $(grep -c ' moving ' "$work/logs/balance" || true) volumes moved"
	fi
	for n in $nodes; do know_peers_if_garage "$n"; done
}
know_peers_if_garage() { [ "$engine" != garage ] || know_peers "$1" </dev/null; }

drain() {
	local n="${1:-}" began=$SECONDS left id
	grep -qx "$n" <<<"$nodes" || die "drain takes a node with the engine"
	left="$(grep -vx "$n" <<<"$nodes")"
	if [ "$engine" = garage ]; then
		id="$(tool "$n" node id -q)"
		nodes="$left"
		# Once its metadata has moved, a node that is removed answers every
		# client "403 No such key". With no storage of its own it still serves
		if [ "${GATEWAY:-no}" = no ]; then
			tool "$(first)" layout remove "${id%%@*}" >/dev/null
		else
			tool "$(first)" layout assign "${id%%@*}" -g -z "$(site "$n")" >/dev/null
		fi
		apply_layout
		# The node that leaves still has to hand over what it has
		nodes+=$'\n'"$n"
		moved || return 1
		nodes="$left"
	else
		local next
		next="$(head -1 <<<"$left")"
		if tool "$next" s3.bucket.filer 2>/dev/null | grep -q "files.*$net.1$n:8888"; then
			tool "$next" s3.bucket.filer -bucket=files -filer="$net.1$next:8888" >"$work/logs/owner" 2>&1 || true
		fi
		# Or new volumes keep coming while the old ones leave. Reads go on
		[ "${MAINTENANCE:-yes}" = no ] || tool "$next" volumeServer.state -nodes "$net.1$n:8080" -maintenanceOn >"$work/logs/maintenance" 2>&1 || true
		SHELL_TIME="${MOVE:-600}" tool "$next" volumeServer.evacuate -node="$net.1$n:8080" -apply >"$work/logs/evacuate" 2>&1 || true
		grep -iE '^error|failed' "$work/logs/evacuate" | sort | uniq -c | head -5 | cut -c1-220 || true
		echo "  evacuated after $((SECONDS - began)) s"
	fi
	echo "  node $n still has $(on "$n" sh -c 'find /data/garage/data /data/seaweedfs/store \( -name "*.dat" -o -path "*garage/data/??/*" \) -type f 2>/dev/null | wc -l' </dev/null) files of objects"
	[ "${KEEP:-no}" = no ] || return 0
	on "$n" sh -c 'docker stop -t 30 engine && docker rm engine' </dev/null >/dev/null
	echo "$left" >"$work/nodes"
	nodes="$left"
	echo "  and is gone after $((SECONDS - began)) s"
}

other_image() { # other_image N: the same engine and data
	on "$1" sh -c 'docker stop -t 30 engine && docker rm engine' </dev/null >/dev/null
	"run_$engine" "$1"
}

upgrade() {
	local n began to="${1:-}"
	on "$(first)" docker image inspect "$to" </dev/null >/dev/null 2>&1 || die "the nodes don't have the image '$to': bed.sh load"
	echo "  from $(image) to $to"
	echo "$to" >"$work/image"
	if [ "${2:-}" = together ]; then
		began=$SECONDS
		each other_image
		wait_healthy 90 && echo "  healthy after $((SECONDS - began)) s" || { echo "  not healthy after $((SECONDS - began)) s"; why; return 1; }
		return
	fi
	for n in $nodes; do
		began=$SECONDS
		other_image "$n"
		wait_healthy 120 && echo "  node $n: healthy after $((SECONDS - began)) s" || { echo "  node $n: not healthy after $((SECONDS - began)) s"; why; return 1; }
	done
}

why() { # what those that keep stopping say
	local n
	for n in $(broken_nodes); do
		echo "  node $n keeps stopping: $(on "$n" docker logs --tail 15 engine </dev/null 2>&1 | tail -6 | cut -c1-240)"
	done
}

# --- limits

s3() { # s3 N METHOD PATH [CURL OPTIONS...]: the answer's code, and its error
	local n="$1" method="$2" path="$3" base code answer="$work/answer.$BASHPID"
	shift 3
	base="$(url "$n")"
	code="$(curl -s -m 20 -o "$answer" -w '%{http_code}' --aws-sigv4 "aws:amz:garage:s3" --user "${S3_USER:-$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY}" \
		-X "$method" "$@" "${base%/files}/$path")" || true
	echo "$code $(sed -nE 's#.*<Code>([^<]*)</Code>.*#\1#p' "$answer" 2>/dev/null | head -1)"
	rm -f "$answer"
}

tell() { printf '  %-58s %s\n' "$1" "$2"; }

limits() {
	local a b n i content="<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>" run="limits-$RANDOM" # a bucket of its own: versioning stays on
	a="$(first)" b="$(tail -1 <<<"$nodes")"
	[ "$engine" != garage ] || tool "$a" key allow --create-bucket bed >/dev/null
	s3 "$a" PUT "$run" >/dev/null
	tell "write only if it isn't there, and it isn't (200)" "$(s3 "$a" PUT "$run/file" -d one -H 'If-None-Match: *')"
	tell "write only if it isn't there, and it is (412)" "$(s3 "$b" PUT "$run/file" -d two -H 'If-None-Match: *')"
	tell "write only if it is still version x, and it isn't (412)" "$(s3 "$b" PUT "$run/file" -d three -H 'If-Match: "00000000000000000000000000000000"')"
	tell "read only if it changed, and it hasn't (304)" "$(s3 "$a" PUT "$run/same" -d one >/dev/null; s3 "$a" GET "$run/same" -H "If-None-Match: \"$(printf one | md5sum | cut -d' ' -f1)\"")"
	for i in $(seq 10); do # the same new name, through all nodes at once
		for n in $nodes $nodes; do s3 "$n" PUT "$run/race-$i" -d "$n" -H 'If-None-Match: *' & done | grep -c '^200' || true
	done >"$work/race"
	tell "of writers racing for one new name, told they won (1)" "$(sort -n "$work/race" | uniq -c | awk '{printf "%s%d in %d races", s, $2, $1; s = ", "}')"
	tell "versioning on (200)" "$(s3 "$a" PUT "$run?versioning=" -d "$content")"
	s3 "$a" PUT "$run/old" -d one >/dev/null
	s3 "$a" PUT "$run/old" -d two >/dev/null
	tell "listing versions (200)" "$(s3 "$a" GET "$run?prefix=old&versions=")"
	tell "a bucket with object lock (200)" "$(s3 "$a" PUT "$run-lock" -H 'x-amz-bucket-object-lock-enabled: true')"
	tell "a file in it, locked until 2100 (200)" "$(s3 "$a" PUT "$run-lock/file" -d one -H 'x-amz-object-lock-mode: COMPLIANCE' -H 'x-amz-object-lock-retain-until-date: 2100-01-01T00:00:00Z')"
	curl -s --aws-sigv4 aws:amz:garage:s3 --user "$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY" "$(url "$a" | sed 's#/files$##')/$run-lock?versions=" >"$work/versions"
	tell "deleting that version (403)" "$(s3 "$a" DELETE "$run-lock/file?versionId=$(sed -nE 's#.*<VersionId>([^<]*)<.*#\1#p' "$work/versions" | head -1)")"
	tell "a bucket policy (204)" "$(s3 "$a" PUT "$run?policy=" -d '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::'"$run"'/public/*"}]}')"
	tell "an ACL for a bucket (200)" "$(s3 "$a" PUT "$run?acl=" -H 'x-amz-acl: public-read' -d '')"
	tell "expiry after a day (200)" "$(s3 "$a" PUT "$run?lifecycle=" -d '<LifecycleConfiguration><Rule><ID>x</ID><Status>Enabled</Status><Filter><Prefix>tmp/</Prefix></Filter><Expiration><Days>1</Days></Expiration></Rule></LifecycleConfiguration>')"
	tell "reading a part of a file (206)" "$(s3 "$a" GET "$run/file" -H 'Range: bytes=1-2')"
	tell "an upload in parts, begun (200)" "$(s3 "$a" POST "$run/parts?uploads=" -d '')"
	tell "a key that isn't known (403)" "$(S3_USER=GK999999999999999999999999:$AWS_SECRET_ACCESS_KEY s3 "$a" GET "$run/file")"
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
up | rounds | stock | speed | busy | limits | moved | grow | drain | upgrade | repair | memory | gone | full | lose | down) "$command" "$@" ;;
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
