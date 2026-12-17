#!/usr/bin/env bash
# What counting each route's traffic costs: the same docktrine-lb image with
# and without the docktrine_traffic handler in its config, in turns, at full
# load. Then it loads configs under traffic and counts failed requests.
# Results go in docs/lb-benchmark.md by hand. Touches nothing but what it
# creates (all named lb-count-*).
#
#   lb/bench/bench-traffic.sh IMAGE
#
# Settings (environment): ROUNDS (6), DURATION (seconds a run, 8),
# RATE (requests a second; as fast as it goes),
# PROXY_CPUS (2-3), BACKEND_CPUS (6-7), CLIENT_CPUS (8-9).
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
image="${1:?usage: bench-traffic.sh IMAGE}"
oha=ghcr.io/hatoo/oha@sha256:9e8cd7468794d692acda410de42738aa1d2fa0268a5c56d1d58581874ee2b0eb
p=lb-count
bin="$root/dist/lb-count-tool"

cleanup() {
	docker rm -f $p-lb $p-backend $p-oha >/dev/null 2>&1 || true
	docker volume rm $p-admin >/dev/null 2>&1 || true
	docker network rm $p >/dev/null 2>&1 || true
	rm -f "$bin" "$bin.json"
}
trap cleanup EXIT
cleanup

mkdir -p "$root/dist"
(cd "$root" && CGO_ENABLED=0 go build -o "$bin" ./lb/bench)
docker network create $p >/dev/null
docker run -d --name $p-backend --network $p --network-alias backend --cpuset-cpus "${BACKEND_CPUS:-6-7}" nginx:1.27-alpine >/dev/null
docker run -d --name $p-lb --network $p --network-alias lb --cpuset-cpus "${PROXY_CPUS:-2-3}" \
	-v $p-admin:/run/docktrine-lb "$image" >/dev/null
sleep 2

apply() { # apply NO_TRAFFIC ROUTES
	docker run --rm --network $p -e NO_TRAFFIC="$1" -v "$bin:/bench:ro" -v $p-admin:/run/docktrine-lb \
		busybox:1.37 /bench apply -routes "$2" >/dev/null
	sleep 1
}
load() { # load NAME OHA-ARGS...
	docker run --rm --name "$1" --network $p --cpuset-cpus "${CLIENT_CPUS:-8-9}" "$oha" --no-tui --insecure \
		--output-format json --connect-to bench.test:443:lb:443 "${@:2}" https://bench.test/
}

apply "" 1
load $p-oha -z 5s -c 64 >/dev/null # warm
# cpu: microseconds of CPU docktrine-lb has used, which says what a request
# costs even when the machine is too busy or throttled for a steady req/s
cpu() { docker exec $p-lb awk '/^usage_usec/ { print $2 }' /sys/fs/cgroup/cpu.stat; }
for i in $(seq "${ROUNDS:-6}"); do
	# The order alternates, so a machine that slows down favours neither
	order=(1 "")
	[ $((i % 2)) = 0 ] || order=("" 1)
	for off in "${order[@]}"; do
		apply "$off" 1
		before="$(cpu)"
		load $p-oha -z "${DURATION:-8}s" -c 64 ${RATE:+-q $RATE} >"$bin.json"
		jq -r --arg w "${off:+plain}" --argjson us "$(($(cpu) - before))" '[(if $w == "" then "counted" else $w end), .summary.requestsPerSec, .latencyPercentiles.p50 * 1000, .latencyPercentiles.p99 * 1000, $us / ([.statusCodeDistribution[]] | add)] | @tsv' "$bin.json"
	done
done | awk -F'\t' '{ printf "%s\t%d req/s\tp50 %.2f ms\tp99 %.2f ms\t%.1f us CPU a request\n", $1, $2, $3, $4, $5
	n[$1]++; r[$1] += $2; a[$1] += $3; b[$1] += $4; u[$1] += $5 }
	END { for (w in n) printf "mean %s: %d req/s, p50 %.3f ms, p99 %.2f ms, %.1f us CPU a request\n", w, r[w] / n[w], a[w] / n[w], b[w] / n[w], u[w] / n[w]
	printf "cost: %.1f%% of req/s, %.1f%% more CPU a request\n", 100 * (1 - (r["counted"] / n["counted"]) / (r["plain"] / n["plain"])), 100 * ((u["counted"] / n["counted"]) / (u["plain"] / n["plain"]) - 1) }'

for off in 1 ""; do
	apply "$off" 1
	load $p-oha -z 20s -c 8 -q 500 >"$bin.json" &
	sleep 2
	for n in 100 1 100 1 100; do apply "$off" $n; sleep 1; done
	wait $!
	jq -r --arg w "${off:+plain}" '"five loads under traffic, \(if $w == "" then "counted" else $w end): \(.statusCodeDistribution) \(.errorDistribution)"' "$bin.json"
	rm -f "$bin.json"
done
