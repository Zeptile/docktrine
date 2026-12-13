#!/usr/bin/env bash
# The load balancer's benchmark: docktrine-lb against Nginx Proxy Manager on
# the same machine, for the targets in docs/roadmap/load-balancer.md
# (Performance targets). Results go in docs/lb-benchmark.md by hand.
#
# Everything runs in containers on one Docker network, each on its own CPUs:
# the backend (nginx) on BACKEND_CPUS, the proxy being measured on
# PROXY_CPUS, the load generator (oha) on CLIENT_CPUS. Touches nothing but
# the containers, volumes and network it creates (all named lb-bench-*).
#
#   lb/bench/bench.sh                 # builds docktrine-lb:bench first
#   lb/bench/bench.sh IMAGE           # benchmarks an image that exists
#
# Settings (environment): DURATION (seconds per run, default 10),
# PROXY_CPUS (2-3), BACKEND_CPUS (6-7), CLIENT_CPUS (8-9), OUT (where the
# raw results go, default dist/lb-bench-results).
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
image="${1:-}"
npm_image=jc21/nginx-proxy-manager:2.13.5
backend_image=nginx:1.27-alpine
busybox=busybox:1.37
# oha publishes only :latest; this is 1.17.0
oha=ghcr.io/hatoo/oha@sha256:9e8cd7468794d692acda410de42738aa1d2fa0268a5c56d1d58581874ee2b0eb

duration="${DURATION:-10}"
proxy_cpus="${PROXY_CPUS:-2-3}"
backend_cpus="${BACKEND_CPUS:-6-7}"
client_cpus="${CLIENT_CPUS:-8-9}"
out="${OUT:-$root/dist/lb-bench-results}"

p=lb-bench
net=$p-net
# Under /dist (ignored by git), where the Docker daemon can see it
bin="$root/dist/lb-bench-tool"

cleanup() {
	docker rm -f $p-lb $p-npm $p-backend $p-oha-h1 $p-oha-h2 >/dev/null 2>&1 || true
	docker volume rm $p-data $p-admin $p-npm-data $p-npm-certs >/dev/null 2>&1 || true
	docker network rm $net >/dev/null 2>&1 || true
	rm -f "$bin"
}
trap cleanup EXIT
cleanup

say() { printf '\n== %s\n' "$*" >&2; }

if [ -z "$image" ]; then
	image=docktrine-lb:bench
	say "Building $image"
	docker build -q -t "$image" "$root/lb" >/dev/null
fi
(cd "$root" && CGO_ENABLED=0 go build -o "$bin" ./lb/bench)
mkdir -p "$out"
rm -f "$out"/*.json

say "Starting the backend, docktrine-lb and NPM"
docker network create $net >/dev/null
docker run -d --name $p-backend --network $net --network-alias backend --cpuset-cpus "$backend_cpus" \
	"$backend_image" >/dev/null
# 10 MB for the throughput run
docker exec $p-backend sh -c 'head -c 10485760 /dev/urandom >/usr/share/nginx/html/10m'
docker run -d --name $p-lb --network $net --network-alias lb --cpuset-cpus "$proxy_cpus" \
	-v $p-data:/data -v $p-admin:/run/docktrine-lb "$image" >/dev/null
docker run -d --name $p-npm --network $net --network-alias npm --cpuset-cpus "$proxy_cpus" \
	-e INITIAL_ADMIN_EMAIL=bench@bench.test -e INITIAL_ADMIN_PASSWORD=bench-password \
	-v $p-npm-data:/data -v $p-npm-certs:/etc/letsencrypt "$npm_image" >/dev/null

# tool ARGS...: the Go helper, next to the admin socket
tool() {
	docker run --rm --network $net -v "$bin:/bench:ro" -v $p-admin:/run/docktrine-lb "$busybox" /bench "$@"
}

for _ in $(seq 30); do
	docker exec $p-lb test -S /run/docktrine-lb/admin.sock 2>/dev/null && break
	sleep 1
done
tool apply -routes 1 >/dev/null
tool npm -email bench@bench.test -password bench-password
say "Images: $image, $npm_image, $backend_image"

# settle: waits for the connections earlier runs left in TIME_WAIT to go.
# NPM opens a new connection to the backend for every request, and with
# ~28,000 local ports, a run right after another one runs out of them.
settle() {
	local c n
	for c in $p-npm $p-lb; do
		for _ in $(seq 90); do
			n="$(docker exec $c sh -c "awk '\$4 == \"06\"' /proc/net/tcp /proc/net/tcp6 | wc -l" 2>/dev/null || echo 0)"
			[ "$n" -gt 1000 ] || break
			sleep 1
		done
	done
}

# run NAME URL TARGET ARGS...: one oha run, saved as NAME.json. TARGET is
# where bench.test resolves to (empty for a plain URL).
run() {
	local name="$1" url="$2" target="$3"
	shift 3
	settle
	local connect=()
	[ -z "$target" ] || connect=(--connect-to "bench.test:443:$target:443")
	docker run --rm --network $net --cpuset-cpus "$client_cpus" "$oha" --no-tui --insecure \
		--output-format json -z "${duration}s" "${connect[@]}" "$@" "$url" >"$out/$name.json"
	jq -r --arg n "$name" '"\($n): \(.summary.requestsPerSec | floor) req/s, p50 \(.latencyPercentiles.p50 * 1000 * 1000 | floor / 1000) ms, p99 \(.latencyPercentiles.p99 * 1000 * 1000 | floor / 1000) ms, success \(.summary.successRate)"' "$out/$name.json" >&2
}

direct=http://backend/
site=https://bench.test/

say "Latency, kept-alive, a steady 2,000 requests a second (HTTP/1.1)"
run latency-h1-direct $direct "" -c 4 -q 2000
run latency-h1-npm $site npm -c 4 -q 2000
run latency-h1-lb $site lb -c 4 -q 2000

say "Latency, kept-alive, a steady 2,000 requests a second (HTTP/2)"
run latency-h2-npm $site npm -c 4 -p 1 -q 2000 --http2
run latency-h2-lb $site lb -c 4 -p 1 -q 2000 --http2

say "Most requests a second, kept-alive, 64 connections (HTTP/1.1)"
run rps-direct $direct "" -c 64
run rps-npm $site npm -c 64
run rps-lb $site lb -c 64

say "Throughput, a 10 MB file, 8 connections"
run bytes-direct http://backend/10m "" -c 8
run bytes-npm https://bench.test/10m npm -c 8
run bytes-lb https://bench.test/10m lb -c 8

say "New TLS handshakes a second, one core (no keep-alive)"
first_cpu="${proxy_cpus%%[-,]*}"
docker update --cpuset-cpus "$first_cpu" $p-lb $p-npm >/dev/null
run tls-npm $site npm -c 32 --disable-keepalive
run tls-lb $site lb -c 32 --disable-keepalive
docker update --cpuset-cpus "$proxy_cpus" $p-lb $p-npm >/dev/null

mem() { docker stats --no-stream --format '{{.MemUsage}}' "$1" | cut -d/ -f1 | tr -d ' '; }
say "Memory with one route: docktrine-lb $(mem $p-lb), NPM $(mem $p-npm)"
docker stop $p-npm >/dev/null

# Before any bigger config, so no other certificates are in memory
say "Memory with 1,000 routes and their certificates"
tool apply -routes 1000 >/dev/null
# Caddy issues the 1,000 certificates in the background
for _ in $(seq 60); do
	issued="$(docker exec $p-lb sh -c 'ls /data/caddy/certificates/local 2>/dev/null | wc -l')"
	[ "$issued" -lt 1000 ] || break
	sleep 2
done
sleep 5
say "docktrine-lb: $(mem $p-lb) with $issued certificates"
mem $p-lb >"$out/memory-1000.txt"

say "Applying configs while traffic flows (500 requests a second each over HTTP/1.1 and HTTP/2)"
tool apply -routes 1 >/dev/null
for proto in h1 h2; do
	flags=()
	[ $proto = h1 ] || flags=(--http2 -p 1)
	docker run -d --name $p-oha-$proto --network $net --cpuset-cpus "$client_cpus" "$oha" --no-tui --insecure \
		--output-format json -z 40s -c 8 -q 500 "${flags[@]}" --connect-to bench.test:443:lb:443 $site >/dev/null
done
sleep 2
for n in 1000 10000 1000 10000 1; do
	tool apply -routes $n | tee -a "$out/apply.json" >&2
	sleep 2
done
for proto in h1 h2; do
	docker wait $p-oha-$proto >/dev/null
	docker logs $p-oha-$proto >"$out/apply-traffic-$proto.json" 2>/dev/null
	docker rm $p-oha-$proto >/dev/null
	jq -r --arg p $proto '"traffic during the reloads (\($p)): \(.summary.successRate * 100)% success, statuses \(.statusCodeDistribution), errors \(.errorDistribution)"' "$out/apply-traffic-$proto.json" >&2
done

say "From rendering a config with a new route to it answering"
for n in 1 1000 1 1000 1 1000; do
	tool live -routes $n | tee -a "$out/live.json" >&2
done

say "Done: raw results in $out"
