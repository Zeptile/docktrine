#!/usr/bin/env bash
# What the evidence on events costs a request: two docktrine-lb images, one
# without it and one with it, in turns, GETs that match nothing at a steady
# rate, the firewall in detect. Touches nothing but what it creates (all
# named lb-labelled-bench-*).
#
#   lb/labelled/bench-evidence.sh WITHOUT WITH
#
# Settings: ROUNDS (5), DURATION (seconds a run, 5), RATE (2000), PROXY_CPUS
# (2-3), BACKEND_CPUS (6-7), CLIENT_CPUS (8-9).
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
images=("${1:?usage: bench-evidence.sh WITHOUT WITH}" "${2:?usage: bench-evidence.sh WITHOUT WITH}")
names=(without with)
oha=ghcr.io/hatoo/oha@sha256:9e8cd7468794d692acda410de42738aa1d2fa0268a5c56d1d58581874ee2b0eb
p=lb-labelled-bench
bin="$root/dist/lb-labelled-bench"
url="https://bench.test/products?id=42&colour=navy&q=blue+shirt"

cleanup() {
	docker rm -f $p-0 $p-1 $p-backend >/dev/null 2>&1 || true
	docker volume rm $p-0 $p-1 >/dev/null 2>&1 || true
	docker network rm $p >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup
mkdir -p "$root/dist"
(cd "$root" && CGO_ENABLED=0 go build -o "$bin" ./lb/bench)
docker network create $p >/dev/null
docker run -d --name $p-backend --network $p --network-alias backend --cpuset-cpus "${BACKEND_CPUS:-6-7}" nginx:1.27-alpine \
	sh -c 'echo ok >/usr/share/nginx/html/products && exec nginx -g "daemon off;"' >/dev/null
load() { # load IMAGE-NUMBER SECONDS
	docker run --rm --network $p --cpuset-cpus "${CLIENT_CPUS:-8-9}" "$oha" --no-tui --insecure --output-format json \
		--connect-to "bench.test:443:$p-$1:443" -z "$2s" -c 64 -q "${RATE:-2000}" "$url"
}
for i in 0 1; do
	docker run -d --name $p-$i --network $p --cpuset-cpus "${PROXY_CPUS:-2-3}" -v $p-$i:/run/docktrine-lb "${images[$i]}" >/dev/null
done
sleep 2
for i in 0 1; do
	docker run --rm --network $p -e WAF=detect -v "$bin:/bench:ro" -v $p-$i:/run/docktrine-lb busybox:1.37 /bench apply -routes 1 >/dev/null
	load $i 3 >/dev/null # warm
done
cpu() { awk '/^usage_usec/ { print $2 }' "/sys/fs/cgroup/system.slice/docker-$(docker inspect -f '{{.Id}}' $p-$1).scope/cpu.stat"; }
for r in $(seq "${ROUNDS:-5}"); do
	for i in $(((r + 1) % 2)) $((r % 2)); do
		before="$(cpu "$i")"
		json="$(load "$i" "${DURATION:-5}")"
		jq -r --arg n "${names[$i]}" --argjson us "$(($(cpu "$i") - before))" \
			'[$n, .latencyPercentiles.p50 * 1000, .latencyPercentiles.p99 * 1000, $us / ([.statusCodeDistribution[]] | add), (.statusCodeDistribution | tostring)] | @tsv' <<<"$json"
	done
done | awk -F'\t' '{ printf "%s\tp50 %.3f ms\tp99 %.2f ms\t%.1f us CPU a request\t%s\n", $1, $2, $3, $4, $5
	n[$1]++; a[$1] += $2; u[$1] += $4 }
	END { printf "with it: p50 %+.3f ms, %+.1f us CPU a request (from %.1f)\n", a["with"] / n["with"] - a["without"] / n["without"], u["with"] / n["with"] - u["without"] / n["without"], u["without"] / n["without"] }'
