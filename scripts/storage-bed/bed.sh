#!/usr/bin/env bash
# The storage test bed: 3 to 5 throwaway nodes, as containers or as virtual
# machines, and the failures to try on them. README.md says what each failure
# is, and is not.
#
#   bed.sh up [containers|vms] [3|4|5]   # containers 3
#   bed.sh status
#   bed.sh on N COMMAND...               # run something on node N
#   bed.sh copy N FILE PATH              # put a file on a node
#   bed.sh load IMAGE...                 # images of this machine, on all nodes
#   bed.sh kill N...                     # everything on it stops at once
#   bed.sh cut N...                      # the power goes (virtual machines)
#   bed.sh stop N...                     # an orderly shutdown
#   bed.sh start N...
#   bed.sh fill N [MB]                   # fill /data, but for MB (0)
#   bed.sh unfill N
#   bed.sh slow N DELAY [RATE] [LOSS]    # each way: slow 2 50ms 20mbit 1%
#   bed.sh apart 40ms,20mbit,1% 1 2 3,4  # sites with slow links between them
#   bed.sh unplug N                      # its network drops everything
#   bed.sh plug N                        # a normal link again, also after apart
#   bed.sh objects put|check ...         # write and check objects, from here
#   bed.sh selftest                      # does every failure do what it says?
#   bed.sh down                          # remove the bed
#   bed.sh clean                         # remove what beds share, to keep nothing
#
# N can be several nodes for kill, cut, stop and start: `cut 1 2 3` is one
# power cut. On the nodes, /data is a disk of its own, and `objects` is there
# too.
#
# Settings (environment):
#   PREFIX     storage-bed: starts every name. Beds with another prefix don't
#              touch each other.
#   NET        172.30.<number at the end of PREFIX, or 0>: nodes are at .11 to
#              .15 of it. No port is opened on this machine.
#   DISK       4: GB of /data on each node
#   VM_MEMORY  1024: MB for each virtual machine
#   CPUS       this machine's fastest cores: which ones the nodes may use
#
# Needs Docker and Go, and /dev/kvm for virtual machines.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
p="${PREFIX:-storage-bed}"
[[ "$p" =~ ^[a-z][a-z0-9-]*$ ]] || { echo "PREFIX takes small letters, digits and dashes, not '$p'" >&2; exit 2; }
number="$(grep -o '[0-9]*$' <<<"$p" || true)"
net="${NET:-172.30.$((10#${number:-0} % 256))}"
label=docktrine.storage-bed
# What beds share is named after what it is made of, so a change makes it anew
made_of() { (cd "$here/node" && cat $* | sha256sum | cut -c1-12); }

say() { printf '== %s  %s\n' "$(date +%T)" "$*" >&2; }
die() { echo "bed.sh: $*" >&2; exit 1; }

nodes() { # the numbers of this bed's nodes
	docker ps -a --filter "label=$label=$p" --format '{{.Label "docktrine.storage-bed.node"}}' | sort -n
}

kind() { # containers or vms
	docker ps -a --filter "label=$label=$p" --format '{{.Label "docktrine.storage-bed.kind"}}' | head -1
}

names() { # names N...: their containers, when they are all in this bed
	local n all
	[ $# -gt 0 ] || die "which node?"
	all="$(nodes)"
	for n in "$@"; do
		grep -qx -- "$n" <<<"$all" || die "there is no node '$n' in $p"
		echo "$p-n$n"
	done
}

on() { # on N COMMAND...
	local name
	name="$(names "$1")"
	[ $# -gt 1 ] || die "run what?"
	docker exec -i "$name" on "${@:2}"
}

link() { # link N ARGUMENTS...
	local name
	name="$(names "$1")"
	docker exec "$name" link "${@:2}"
}

copy() { # copy N FILE PATH
	on "$1" sh -c 'cat >"$1" && chmod "$2" "$1"' sh "$3" "$(stat -c %a "$2")" <"$2"
}

ready() { # ready N: Docker answers and /data is there
	docker exec "$p-n$1" on sh -c 'mountpoint -q /data && docker info' </dev/null
}

wait_ready() { # wait_ready N...: all at the same time
	local n end=$((SECONDS + 180)) waiting=()
	for n in "$@"; do
		(until ready "$n" >/dev/null 2>&1; do
			if [ $SECONDS -ge $end ] || [ "$(docker inspect -f '{{.State.Running}}' "$p-n$n")" != true ]; then
				echo "node $n didn't start:" >&2
				docker logs --tail 20 "$p-n$n" >&2
				exit 1
			fi
			sleep 0.5
		done) &
		waiting+=($!)
	done
	for n in "${waiting[@]}"; do wait "$n" || return 1; done
}

fastest_cpus() { # a machine can't move between kinds of cores
	local file best=0 speed list=()
	for file in /sys/devices/system/cpu/cpu[0-9]*/cpufreq/cpuinfo_max_freq; do
		[ -e "$file" ] || { echo "0-$(($(nproc --all) - 1))"; return; }
		speed="$(cat "$file")"
		[ "$speed" -le "$best" ] || { best=$speed; list=(); }
		[ "$speed" -lt "$best" ] || { file="${file%/cpufreq/*}"; list+=("${file##*cpu}"); }
	done
	(IFS=,; echo "${list[*]}")
}

build_objects() { # build_objects FILE
	(cd "$here" && CGO_ENABLED=0 go build -o "$1" ./objects)
}

prepare() { # prepare containers|vms: the image, and the machines' first disk
	local target=container
	[ "$1" = containers ] || target=vm
	# One bed at a time: the others then find it made
	exec 9>"${XDG_RUNTIME_DIR:-/tmp}/docktrine-storage-bed-$target.lock"
	flock 9
	image="docktrine-storage-bed-$target:$(made_of Dockerfile link "container/* vm/*")"
	if ! docker image inspect "$image" >/dev/null 2>&1; then
		say "Building $image"
		docker build -q --target $target --label $label.shared=1 -t "$image" "$here/node" >/dev/null
	fi
	if [ $target = vm ]; then
		base="docktrine-storage-bed-base-$(made_of Dockerfile vm/prepare vm/qemu)"
		if ! docker run --rm -v "$base:/base" --entrypoint test "$image" -e /base/base.qcow2; then
			say "Installing Debian and Docker on the disk the machines start from"
			docker volume rm "$base" >/dev/null
			docker volume create --label $label.shared=1 "$base" >/dev/null
			docker run --rm --name "$base" --label $label.shared=1 --device /dev/kvm --dns 1.1.1.1 \
				--cpuset-cpus "$cpus" -e MEMORY=1024 -v "$base:/base" --entrypoint prepare "$image" \
				>"$tmp/prepare" 2>&1 || { tail -40 "$tmp/prepare" >&2; die "that failed"; }
		fi
	fi
	exec 9>&-
}

up() {
	local kind="${1:-containers}" count="${2:-3}" n run
	[[ "$kind" =~ ^(containers|vms)$ ]] || die "up takes containers or vms, not '$kind'"
	[[ "$count" =~ ^[345]$ ]] || die "a bed has 3 to 5 nodes, not '$count'"
	[ -z "$(nodes)" ] || die "$p is up already"
	[ "$kind" = containers ] || [ -w /dev/kvm ] || die "virtual machines need /dev/kvm"
	cpus="${CPUS:-$(fastest_cpus)}"
	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT
	build_objects "$tmp/objects"
	prepare "$kind"

	say "$count $kind, $net.11 and on"
	docker network create --label "$label=$p" --subnet "$net.0/24" --ip-range "$net.128/25" \
		--gateway "$net.1" "$p" >/dev/null
	for n in $(seq "$count"); do
		docker volume create --label "$label=$p" "$p-n$n" >/dev/null
		run=(docker run -d --name "$p-n$n" --hostname "$p-n$n" --network "$p" --cpuset-cpus "$cpus"
			--label "$label=$p" --label "$label.node=$n" --label "$label.kind=$kind"
			-v "$p-n$n:/bed" -e "DISK=${DISK:-4}")
		if [ "$kind" = containers ]; then
			run+=(--privileged --dns 1.1.1.1 --ip "$net.1$n")
		else
			run+=(--device /dev/kvm --device /dev/net/tun --cap-add NET_ADMIN -v "$base:/base:ro"
				-e "NAME=$p-n$n" -e "ADDRESS=$net.1$n" -e "GATEWAY=$net.1" -e "MEMORY=${VM_MEMORY:-1024}"
				-e "MAC=$(printf '52:54:%02x:%02x:%02x' $((${net##*.} % 256)) $((RANDOM % 256)) "$n")")
		fi
		"${run[@]}" "$image" >/dev/null
	done
	wait_ready $(seq "$count")
	for n in $(seq "$count"); do
		# Its exit code also counts warnings, and only its end matters here
		[ "$kind" = containers ] || on "$n" timeout 120 cloud-init status --wait </dev/null >/dev/null || true
		copy "$n" "$tmp/objects" /usr/local/bin/objects
		# The machine's disk is only sure of it after this
		on "$n" sync
	done
	say "Up"
}

status() {
	local n state
	[ -n "$(nodes)" ] || die "$p isn't up"
	for n in $(nodes); do
		state="$(docker inspect -f '{{.State.Status}}' "$p-n$n")"
		if [ "$state" = running ]; then
			state="$(on "$n" df -h /data </dev/null 2>/dev/null | awk 'END {print "/data " $5 " of " $2}')" ||
				state="doesn't answer"
			state="running, $state, link $(link "$n" show)"
		fi
		echo "n$n  $net.1$n  $(kind)  $state"
	done
}

kill_nodes() {
	local all n
	all="$(names "$@")"
	# What a container wrote is this machine's kernel's to finish. For the
	# same on a virtual machine, its own kernel finishes first, and holds back
	# writes that come after: those are never confirmed
	if [ "$(kind)" = vms ]; then
		for n in "$@"; do
			on "$n" timeout 60 sh -c 'sync; fsfreeze -f /data && fsfreeze -f /' </dev/null ||
				die "node $n doesn't finish its writes, so nothing was killed"
		done
	fi
	docker kill $all >/dev/null
}

cut_power() {
	local all
	all="$(names "$@")"
	[ "$(kind)" = vms ] ||
		die "a container has no power to cut: this machine's kernel would still write what it holds. Use a bed of vms"
	docker kill $all >/dev/null
}

stop_nodes() {
	local all n
	all="$(names "$@")"
	if [ "$(kind)" = containers ]; then
		docker stop -t 60 $all >/dev/null
		return
	fi
	for n in "$@"; do on "$n" systemctl poweroff </dev/null || true; done
	timeout 120 docker wait $all >/dev/null || die "still running after 2 minutes: $*"
}

start_nodes() {
	local all
	all="$(names "$@")"
	docker start $all >/dev/null
	wait_ready "$@"
}

fill() { # fill N [MB]
	[[ "${2:-0}" =~ ^[0-9]+$ ]] || die "fill takes a number of MB, not '$2'"
	on "$1" sh -s "${2:-0}" <<-'EOF'
		rm -f /data/bed-fill*
		free=$(($(df -Pk /data | awk 'END {print $4}') - $1 * 1024))
		[ $free -gt 0 ] || { echo "no more than that was free already"; exit; }
		# The space is taken, without writing it: not on this machine's disk either
		fallocate -l ${free}K /data/bed-fill 2>/dev/null
		# The file system needs a little for itself, so the last bit goes by hand
		[ $1 -gt 0 ] || dd if=/dev/zero of=/data/bed-fill-rest bs=4k 2>/dev/null
		sync
		df -h /data
	EOF
}

apart() { # apart DELAY[,RATE[,LOSS]] SITE SITE...: each site is nodes, like 3,4
	local speed="${1:-}" site n others
	[ $# -ge 3 ] || die "apart takes a delay and at least two sites: apart 40ms,20mbit 1 2 3,4"
	shift
	names ${*//,/ } >/dev/null
	for site in "$@"; do
		# Each node delays what it sends, so there and back is twice the delay
		others="$(for n in ${*//,/ }; do [[ ",$site," == *",$n,"* ]] || echo "$net.1$n"; done)"
		for n in ${site//,/ }; do link "$n" far "$speed" $others; done
	done
}

down() {
	local ids
	# With what stands beside the nodes, like litestream.sh's outside S3
	ids="$(docker ps -aq --filter "label=$label=$p"; docker ps -aq --filter "label=$label.beside=$p")"
	[ -z "$ids" ] || docker rm -fv $ids >/dev/null
	ids="$(docker volume ls -q --filter "label=$label=$p")"
	[ -z "$ids" ] || docker volume rm $ids >/dev/null
	ids="$(docker network ls -q --filter "label=$label=$p")"
	[ -z "$ids" ] || docker network rm $ids >/dev/null
}

clean() {
	local ids
	[ -z "$(docker ps -aq --filter "label=$label")" ] || die "a bed is still up: $(docker ps -a --filter "label=$label" --format '{{.Names}}' | tr '\n' ' ')"
	ids="$(docker volume ls -q --filter "label=$label.shared")"
	[ -z "$ids" ] || docker volume rm $ids >/dev/null
	ids="$(docker image ls -q --filter "label=$label.shared" | sort -u)"
	[ -z "$ids" ] || docker rmi -f $ids >/dev/null
}

# The self-test: each failure, and what it must and must not lose.
selftest() {
	local failures=0
	[ -n "$(nodes)" ] || die "$p isn't up"
	lists="$(mktemp -d)"
	trap 'rm -rf "$lists"' EXIT

	expect() { # expect yes|no WHAT COMMAND...
		local want="$1" what="$2" got=yes
		shift 2
		"$@" >"$lists/out" 2>&1 || got=no
		if [ "$got" = "$want" ]; then
			printf 'ok      %s  (%s)\n' "$what" "$(grep -E 'checked:|written|rtt' "$lists/out" | tail -1)"
		else
			printf 'WRONG   %s\n' "$what"
			tail -5 "$lists/out"
			failures=$((failures + 1))
		fi
	}
	# while_writing LIST FAILURE [OPTION]: node 1 writes for as long as it lives
	while_writing() {
		on 1 objects put -dir /data/selftest -list - -for 60s -max 20000 ${3:-} \
			</dev/null >"$lists/$1" 2>/dev/null &
		local writer=$!
		sleep 3
		"$2" 1
		wait $writer || true
		start_nodes 1
	}
	check() { on 1 objects check -dir /data/selftest -list - <"$lists/$1"; }
	lost_some() { ! check "$1" && grep -Eq ' [1-9][0-9]* (missing|changed)' "$lists/out" && grep -q ' 0 unreadable' "$lists/out"; }
	ping_1() { on 2 ping -c 5 -i 0.3 -W 2 "$net.11" </dev/null; }
	slower_than() { ping_1 | tee /dev/stderr | awk -F/ -v least="$1" '/^rtt/ {exit !($5 + 0 >= least)}'; }

	while_writing killed kill_nodes
	expect yes "a kill loses nothing that was written" check killed
	if [ "$(kind)" = vms ]; then
		while_writing synced cut_power -sync
		expect yes "a power cut loses nothing that was synced" check synced
		while_writing unsynced cut_power
		expect yes "a power cut loses what was not" lost_some unsynced
		expect yes "and nothing from before" check synced
	else
		expect no "a container's power can't be cut" "$0" cut 1
	fi
	expect yes "a shutdown and a start" eval 'stop_nodes 1 && start_nodes 1 && check killed'

	fill 1 >/dev/null
	expect no "a full disk takes no objects" on 1 objects put -dir /data/selftest -list - -count 5 </dev/null
	expect yes "and keeps what it had" check killed
	unfill 1
	expect yes "with room again, it does" on 1 objects put -dir /data/selftest -list - -count 5 </dev/null

	expect yes "a normal link" ping_1
	link 1 slow 50ms
	expect yes "a slow link: 100 ms there and back" slower_than 100
	kill_nodes 1
	start_nodes 1
	expect yes "still slow after a restart" slower_than 100
	expect no "a delay that isn't one is refused" link 1 slow soon
	expect yes "and leaves a normal link" eval '[ "$(link 1 show)" = up ] && ! slower_than 50'
	link 1 down
	expect no "an unplugged node" ping_1
	expect yes "is still there to run commands on" on 1 true
	link 1 up
	expect yes "plugged in again" ping_1
	apart 50ms,20mbit 1 2
	expect yes "sites apart: 100 ms there and back" slower_than 100
	here_1() { ping -c 3 -i 0.3 "$net.11" | tee /dev/stderr | awk -F/ '/^rtt/ {exit !($5 + 0 < 20)}'; }
	expect yes "but not from here" here_1
	link 1 up
	link 2 up
	expect yes "and together again" eval '! slower_than 50'

	on 1 sh -c 'cd /data/selftest/* 2>/dev/null || cd "$(ls -d /data/selftest/* | head -1)"
		rm 000001; printf x | dd of=000002 bs=1 seek=100 conv=notrunc 2>/dev/null' </dev/null
	damaged() { ! check killed && grep -q ' 1 missing, 1 changed, 0 unreadable' "$lists/out"; }
	expect yes "a deleted and a damaged object are found" damaged

	on 1 rm -rf /data/selftest </dev/null
	[ $failures = 0 ] || die "$failures of these went wrong"
}

unfill() { on "$1" sh -c 'rm -f /data/bed-fill* && sync' </dev/null; }

command="${1:-}"
[ $# = 0 ] || shift
case "$command" in
up | status | on | copy | apart | fill | unfill | down | clean | selftest) "$command" "$@" ;;
load) for n in $(nodes); do docker save "$@" | on "$n" docker load -q; done ;;
kill) kill_nodes "$@" ;;
cut) cut_power "$@" ;;
stop) stop_nodes "$@" ;;
start) start_nodes "$@" ;;
slow) link "${1:-}" slow "${@:2}" ;;
unplug) link "${1:-}" down ;;
plug) link "${1:-}" up ;;
objects)
	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT
	build_objects "$tmp/objects"
	"$tmp/objects" "$@"
	;;
*)
	sed -n '/^# *bed.sh up/,/^set/{/^set/d;s/^# \{0,1\}//;p}' "$0"
	exit 2
	;;
esac
