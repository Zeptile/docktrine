#!/usr/bin/env bash
# What rate limits (docktrine_limit) cost, on a docktrine-lb image: latency
# and CPU a request they add, GETs at a steady rate, with and without
# LIMITS limits that match every request, in turns. About a minute.
#
# Results go in lb/bench/README.md by hand. Touches nothing but what it
# creates (all named lb-limits-*).
#
#   lb/bench/bench-limits.sh IMAGE
#
# Settings (environment): LIMITS (3), ROUNDS (4), DURATION (seconds a run,
# 5), RATE (2000), PROXY_CPUS (2-3), BACKEND_CPUS (6-7), CLIENT_CPUS (8-9).
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
image="${1:?usage: bench-limits.sh IMAGE}"
oha=ghcr.io/hatoo/oha@sha256:9e8cd7468794d692acda410de42738aa1d2fa0268a5c56d1d58581874ee2b0eb
p=lb-limits
bin="$root/dist/lb-limits-tool"
duration="${DURATION:-5}"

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
cgroup="/sys/fs/cgroup/system.slice/docker-$(docker inspect -f '{{.Id}}' $p-lb).scope"

apply() { # apply LIMITS
	docker run --rm --network $p -e "LIMITS=$1" -v "$bin:/bench:ro" -v $p-admin:/run/docktrine-lb \
		busybox:1.37 /bench apply -routes 1 >/dev/null
	sleep 1
}
load() {
	docker run --rm --name $p-oha --network $p --cpuset-cpus "${CLIENT_CPUS:-8-9}" "$oha" \
		--no-tui --insecure --output-format json --connect-to bench.test:443:lb:443 -c 64 "$@" https://bench.test/products?id=42
}
cpu() { awk '/^usage_usec/ { print $2 }' "$cgroup/cpu.stat"; }

apply 0
load -z 3s >/dev/null # warm
for i in $(seq "${ROUNDS:-4}"); do
	order=(0 "${LIMITS:-3}")
	[ $((i % 2)) = 0 ] || order=("${LIMITS:-3}" 0)
	for n in "${order[@]}"; do
		apply "$n"
		before="$(cpu)"
		load -z "${duration}s" -q "${RATE:-2000}" >"$bin.json"
		jq -r --arg n "$n" --argjson us "$(($(cpu) - before))" '[$n, .summary.requestsPerSec, .latencyPercentiles.p50 * 1000, .latencyPercentiles.p99 * 1000, $us / ([.statusCodeDistribution[]] | add), (.statusCodeDistribution | tostring)] | @tsv' "$bin.json"
	done
done | awk -F'\t' '{ printf "%s limits\t%d req/s\tp50 %.3f ms\tp99 %.2f ms\t%.1f us CPU a request\t%s\n", $1, $2, $3, $4, $5, $6
	k = $1 ? "on" : "off"; n[k]++; a[k] += $3; b[k] += $4; u[k] += $5 }
	END { for (m in n) printf "mean %s: p50 %.3f ms, p99 %.2f ms, %.1f us CPU a request\n", m, a[m] / n[m], b[m] / n[m], u[m] / n[m] }'
