#!/usr/bin/env bash
# The load balancer's TCP benchmark: a TCP route through docktrine-lb
# against the same backend's port published by Docker. Results go in
# docs/lb-benchmark.md ("TCP routes") by hand.
#
# As on a gateway, docktrine-lb runs on the host's network and the backend
# on a bridge network. The client runs on the host and connects to the
# bridge's gateway address: to the route's port (Caddy, then the backend)
# or to the published port (Docker's DNAT, in the kernel). Each runs on its
# own CPUs: the backend on BACKEND_CPUS, docktrine-lb on PROXY_CPUS, the
# client on CLIENT_CPUS. Touches nothing but the containers, volumes and
# network it creates (all named lb-bench-l4-*), and the host ports
# ECHO_PORT/SINK_PORT (the routes) and +2000 (published).
#
#   lb/bench/bench-l4.sh                 # builds docktrine-lb:bench first
#   lb/bench/bench-l4.sh IMAGE           # benchmarks an image that exists
#
# Settings (environment): DURATION (seconds per run, default 10),
# PROXY_CPUS (2-3), BACKEND_CPUS (6-7), CLIENT_CPUS (8-9), ECHO_PORT
# (17000), SINK_PORT (17001), OUT (default dist/lb-bench-results).
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
image="${1:-}"
alpine=alpine:3.22

duration="${DURATION:-10}"
proxy_cpus="${PROXY_CPUS:-2-3}"
backend_cpus="${BACKEND_CPUS:-6-7}"
client_cpus="${CLIENT_CPUS:-8-9}"
echo_port="${ECHO_PORT:-17000}"
sink_port="${SINK_PORT:-17001}"
out="${OUT:-$root/dist/lb-bench-results}"

p=lb-bench-l4
net=$p-net
bin="$root/dist/lb-bench-tool"

cleanup() {
	docker rm -f $p-lb $p-backend >/dev/null 2>&1 || true
	docker volume rm $p-data $p-admin >/dev/null 2>&1 || true
	docker network rm $net >/dev/null 2>&1 || true
	rm -f "$bin"
}
trap cleanup EXIT
cleanup

say() { printf '\n== %s\n' "$*" >&2; }

for port in "$echo_port" "$sink_port" $((echo_port + 2000)) $((sink_port + 2000)); do
	if ss -Htln "sport = :$port" | grep -q .; then
		echo "port $port is taken on this machine: set ECHO_PORT and SINK_PORT" >&2
		exit 1
	fi
done

if [ -z "$image" ]; then
	image=docktrine-lb:bench
	say "Building $image"
	docker build -q -t "$image" "$root/lb" >/dev/null
fi
(cd "$root" && CGO_ENABLED=0 go build -o "$bin" ./lb/bench)
mkdir -p "$out"
rm -f "$out"/tcp-*.json

say "Starting the backend and docktrine-lb"
docker network create $net >/dev/null
docker run -d --name $p-backend --network $net --cpuset-cpus "$backend_cpus" \
	-p $((echo_port + 2000)):9000 -p $((sink_port + 2000)):9001 \
	-v "$bin:/bench:ro" "$alpine" /bench serve >/dev/null
docker run -d --name $p-lb --network host --cpuset-cpus "$proxy_cpus" \
	-v $p-data:/data -v $p-admin:/run/docktrine-lb "$image" >/dev/null
for _ in $(seq 30); do
	docker exec $p-lb test -S /run/docktrine-lb/admin.sock 2>/dev/null && break
	sleep 1
done
backend_ip="$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" $p-backend)"
gw="$(docker network inspect -f '{{(index .IPAM.Config 0).Gateway}}' $net)"
docker run --rm -v "$bin:/bench:ro" -v $p-admin:/run/docktrine-lb "$alpine" \
	/bench l4 -echo-port "$echo_port" -echo "$backend_ip:9000" -sink-port "$sink_port" -sink "$backend_ip:9001"
say "Image: $image; the client connects to $gw"

# settle: waits for the connections earlier runs left in TIME_WAIT on this
# machine (docktrine-lb's to the backend) to go, so a run doesn't run out
# of local ports
settle() {
	for _ in $(seq 120); do
		[ "$(ss -Htan state time-wait | wc -l)" -gt 2000 ] || return 0
		sleep 1
	done
}

# run NAME ARGS...: one client run, saved as NAME.json
run() {
	local name="$1"
	shift
	settle
	taskset -c "$client_cpus" "$bin" tcp -d "${duration}s" "$@" >"$out/$name.json"
	jq -r --arg n "$name" 'if .mode == "bytes"
		then "\($n): \(.mb_per_s | floor) MB/s (\(.gbit_per_s * 10 | floor / 10) Gbit/s), errors \(.errors)"
		else "\($n): \(.per_s | floor)/s, p50 \(.p50_ms) ms, p99 \(.p99_ms) ms, errors \(.errors)" end' "$out/$name.json" >&2
}

direct_echo="$gw:$((echo_port + 2000))"
direct_sink="$gw:$((sink_port + 2000))"
lb_echo="$gw:$echo_port"
lb_sink="$gw:$sink_port"

say "Round trips on open connections, a steady 2,000 a second (4 connections)"
run tcp-rtt-direct -addr "$direct_echo" -mode rtt -c 4 -q 500
run tcp-rtt-lb -addr "$lb_echo" -mode rtt -c 4 -q 500

say "Connection setup (connect, one byte there and back, close), a steady 500 a second"
run tcp-connect-direct -addr "$direct_echo" -mode connect -c 4 -q 125
run tcp-connect-lb -addr "$lb_echo" -mode connect -c 4 -q 125

say "Most new connections a second, 32 at a time, one proxy core (3 seconds)"
first_cpu="${proxy_cpus%%[-,]*}"
docker update --cpuset-cpus "$first_cpu" $p-lb >/dev/null
run tcp-cps-direct -addr "$direct_echo" -mode connect -c 32 -d 3s
run tcp-cps-lb -addr "$lb_echo" -mode connect -c 32 -d 3s
docker update --cpuset-cpus "$proxy_cpus" $p-lb >/dev/null

say "Throughput, one connection and 8"
run tcp-bytes1-direct -addr "$direct_sink" -mode bytes -c 1
run tcp-bytes1-lb -addr "$lb_sink" -mode bytes -c 1
run tcp-bytes8-direct -addr "$direct_sink" -mode bytes -c 8
run tcp-bytes8-lb -addr "$lb_sink" -mode bytes -c 8

say "Memory: docktrine-lb $(docker stats --no-stream --format '{{.MemUsage}}' $p-lb | cut -d/ -f1)"
say "Done: raw results in $out"
