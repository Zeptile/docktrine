#!/usr/bin/env bash
# WireGuard between the nodes of a test bed of 5 virtual machines
# (bed.sh up vms 5): straight from node to node, or through the last one as
# the gateway, and what each costs.
#
#   network.sh mode plain          # no WireGuard
#   network.sh mode direct         # WireGuard straight between the nodes
#   network.sh mode hub [N...]     # through the gateway: all, or only to and from these
#   network.sh measure [FROM TO]   # speed, latency and load on the gateway (1 2)
#   network.sh during COMMAND...   # run it here; what it did to the gateway meanwhile
#   network.sh slow DELAY RATE     # the gateway's own link to everyone; `slow off` ends it
#   network.sh lose [SECONDS]      # the gateway is gone for so long (25), while the engine is in use
#   network.sh down
#
# The nodes keep their addresses in every mode, and only the way between them
# changes, so an engine can go on running. This machine always reaches them
# without WireGuard.
#
# The gateway has one CPU, as small servers do, or GATEWAY_CPUS=2. It also
# answers web requests, and `measure` and `during` say how fast.
# SECONDS_EACH (10) is how long one speed is measured.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
export PREFIX="${PREFIX:-storage-bed}"
number="$(grep -o '[0-9]*$' <<<"$PREFIX" || true)"
number=$((10#${number:-0} % 256))
net="${NET:-172.30.$number}"
under="10.$number.0" # what WireGuard itself is sent over
work="${WORK:-/tmp/$PREFIX}"
gateway=5
members="1 2 3 4"
long="${SECONDS_EACH:-10}"
mkdir -p "$work/keys" "$work/logs"

die() { echo "network.sh: $*" >&2; exit 1; }
on() { docker exec -i "$PREFIX-n$1" on "${@:2}"; }
each() { # each FUNCTION N...: at the same time
	local n waiting=() failed=0
	for n in "${@:2}"; do "$1" "$n" </dev/null & waiting+=($!); done
	for n in "${waiting[@]}"; do wait "$n" || failed=1; done
	return $failed
}

up() { # also after a power cut, which takes all of it
	one() {
		on "$1" sh -s "$under.1$1" <<-'EOS' >"$work/keys/$1"
			set -e
			command -v wg >/dev/null && command -v iperf3 >/dev/null ||
				DEBIAN_FRONTEND=noninteractive apt-get install -y -q wireguard-tools iperf3 >/dev/null 2>&1
			ip addr replace $1/24 dev lan
			[ -e /etc/bed-wg.key ] || (umask 077; wg genkey >/etc/bed-wg.key)
			ip link show wg0 >/dev/null 2>&1 || ip link add wg0 type wireguard
			wg set wg0 listen-port 51820 private-key /etc/bed-wg.key
			ip link set wg0 mtu 1420 up
			pgrep -x iperf3 >/dev/null || iperf3 -s -D
			wg pubkey </etc/bed-wg.key
		EOS
	}
	each one $members $gateway || die "a node doesn't answer"
	on $gateway sh -s "${GATEWAY_CPUS:-1}" <<-'EOS' >/dev/null
		set -e
		sysctl -qw net.ipv4.ip_forward=1
		# Docker drops what it doesn't know
		iptables -C FORWARD -i wg0 -o wg0 -j ACCEPT 2>/dev/null || iptables -I FORWARD -i wg0 -o wg0 -j ACCEPT
		echo $(($1 > 1)) >/sys/devices/system/cpu/cpu1/online
		docker inspect web >/dev/null 2>&1 || docker run -d --name web --network host caddy:2 caddy respond --listen :80 hello
	EOS
}

mode() { # mode plain|direct|hub [N...]
	local way="${1:-}" through
	[[ "$way" =~ ^(plain|direct|hub)$ ]] || die "mode takes plain, direct or hub"
	shift
	up
	through=" ${*:-$members} "
	[ "$way" = hub ] || through=" "
	via_hub() { [ "$1" = $gateway ] || [ "$2" = $gateway ] || [[ "$through" == *" $1 "* || "$through" == *" $2 "* ]]; }
	one() {
		local n="$1" other allowed="" script
		script="for p in \$(wg show wg0 peers); do wg set wg0 peer \$p remove; done; ip route flush dev wg0;"
		if [ "$way" != plain ]; then
			for other in $members; do
				[ "$other" != "$n" ] || continue
				if [ "$n" != $gateway ] && via_hub "$n" "$other"; then
					allowed+="$net.1$other/32,"
				else
					script+="wg set wg0 peer $(cat "$work/keys/$other") endpoint $under.1$other:51820 persistent-keepalive 25 allowed-ips $net.1$other/32;"
				fi
				script+="ip route replace $net.1$other/32 dev wg0 src $net.1$n;"
			done
			[ "$n" = $gateway ] || [ -z "$allowed" ] ||
				script+="wg set wg0 peer $(cat "$work/keys/$gateway") endpoint $under.1$gateway:51820 persistent-keepalive 25 allowed-ips ${allowed%,};"
		fi
		on "$n" sh -c "$script"
	}
	each one $members $gateway || die "a node didn't take it"
	echo "$way ${*:-}" >"$work/mode"
	local n
	for n in 2 3 4; do
		[ "$way" = plain ] || on 1 ip route get "$net.1$n" </dev/null | grep -q wg0 || die "node 1 doesn't use WireGuard to node $n"
		# WireGuard tries again only after 5 s when the other side wasn't ready
		on 1 timeout 15 sh -c "until ping -c 1 -W 1 $net.1$n; do sleep 0.5; done" </dev/null >/dev/null || die "node 1 doesn't reach node $n"
	done
}

# --- what it does to the gateway

counters() { # busy and all ticks, and bytes that came in over its link
	on $gateway sh -c 'awk "/^cpu / {t = 0; for (i = 2; i <= 9; i++) t += \$i; print t - \$5 - \$6, t, \$8}" /proc/stat; cat /sys/class/net/lan/statistics/rx_bytes' </dev/null | xargs
}

web() { # web FILE: a request every 50 ms until FILE is gone
	while [ -e "$1" ]; do
		curl -s -o /dev/null -m 5 -w '%{time_total} %{http_code}\n' "http://$net.1$gateway/" || true
		sleep 0.05
	done >"$1.times"
}

during() {
	local before after began code=0 pid flag="$work/web-$$"
	touch "$flag"
	web "$flag" & pid=$!
	before="$(counters)" began="$(date +%s%3N)"
	"$@" || code=$?
	began=$(($(date +%s%3N) - began)) after="$(counters)"
	rm -f "$flag"
	wait $pid || true
	awk -v ms="$began" -v b="$before" -v a="$after" 'BEGIN {
		split(b, x, " "); split(a, y, " "); t = y[2] - x[2]; if (t < 1) t = 1
		printf "  gateway: %.0f%% of its CPU busy (%.0f%% in the network part of the kernel), %.0f MB came in, %.0f Mbit/s\n",
			100 * (y[1] - x[1]) / t, 100 * (y[3] - x[3]) / t, (y[4] - x[4]) / 1e6, (y[4] - x[4]) * 8 / 1e3 / ms }'
	sort -n "$flag.times" | awk '{v[NR] = $1 * 1000; if ($2 != 200) bad++} END {
		last = int(NR * 0.99); if (last < 1) last = 1
		printf "  its web requests: half within %.1f ms, 99%% within %.1f ms, slowest %.1f ms, %d of %d failed\n", v[int((NR + 1) / 2)], v[last], v[NR], bad, NR }'
	rm -f "$flag.times"
	return $code
}

measure() {
	local from="${1:-1}" to="${2:-2}" streams
	echo "$(cat "$work/mode" 2>/dev/null || echo plain), node $from to node $to"
	echo "  quiet: $(on "$from" ping -c 20 -i 0.1 "$net.1$to" </dev/null | tail -1)"
	for streams in 1 8; do
		one() {
			on "$from" ping -c $((long * 5 - 5)) -i 0.2 "$net.1$to" </dev/null >"$work/logs/ping" &
			on "$from" iperf3 -J -c "$net.1$to" -t "$long" -P $streams </dev/null >"$work/logs/iperf"
			wait $!
		}
		during one >"$work/logs/during"
		echo "  $streams at a time: $(jq -r '"\(.end.sum_received.bits_per_second / 1e6 | floor) Mbit/s, \(.end.sum_sent.retransmits) sent again"' "$work/logs/iperf"), $(tail -1 "$work/logs/ping")"
		cat "$work/logs/during"
	done
}

lose() { # the gateway vanishes while the engine is in use, and comes back
	"$here/engines.sh" busy sh -c "sleep 5; '$here/bed.sh' unplug $gateway; sleep ${1:-25}; '$here/bed.sh' plug $gateway; sleep 10"
}

slow() {
	if [ "${1:-}" = off ]; then "$here/bed.sh" plug $gateway; else "$here/bed.sh" slow $gateway "$@"; fi
}

down() {
	one() { on "$1" sh -c "ip link del wg0 2>/dev/null; ip addr del $under.1$1/24 dev lan 2>/dev/null; pkill -x iperf3; rm -f /etc/bed-wg.key; true"; }
	each one $members $gateway
	on $gateway sh -c 'docker rm -f web >/dev/null 2>&1; echo 1 >/sys/devices/system/cpu/cpu1/online' </dev/null
	rm -rf "$work/keys" "$work/mode"
}

command="${1:-}"
[ $# = 0 ] || shift
case "$command" in
mode | measure | during | slow | lose | down) "$command" "$@" ;;
*)
	sed -n '/^# *network.sh mode plain/,/^set/{/^set/d;s/^# \{0,1\}//;p}' "$0"
	exit 2
	;;
esac
