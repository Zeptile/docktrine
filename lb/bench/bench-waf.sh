#!/usr/bin/env bash
# What the firewall (docktrine_waf) costs, on a docktrine-lb image:
#
#  1. latency and CPU a request it adds, GETs at a steady rate, with and
#     without the handler, in turns;
#  2. memory per distinct WAF: 1, then 11 and 21 routes with a setting each;
#  3. memory and CPU per request in flight, by body size (16 KiB to 8 MiB,
#     JSON and a multipart upload), the body limit set to the body's size
#     so all of it is inspected.
#
# Results go in lb/README.md by hand. Touches nothing but what it creates
# (all named lb-waf-*).
#
#   lb/bench/bench-waf.sh IMAGE
#
# Settings (environment): ROUNDS (4), DURATION (seconds a run, 8),
# RATE (2000), SIZES (KiB: "16 64 256 1024 8192"), INFLIGHT (16),
# PROXY_CPUS (2-3), BACKEND_CPUS (6-7), CLIENT_CPUS (8-9).
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
image="${1:?usage: bench-waf.sh IMAGE}"
oha=ghcr.io/hatoo/oha@sha256:9e8cd7468794d692acda410de42738aa1d2fa0268a5c56d1d58581874ee2b0eb
p=lb-waf
bin="$root/dist/lb-waf-tool"
bodies="$root/dist/lb-waf-bodies"
duration="${DURATION:-8}"

cleanup() {
	docker rm -f $p-lb $p-backend $p-oha >/dev/null 2>&1 || true
	docker volume rm $p-admin >/dev/null 2>&1 || true
	docker network rm $p >/dev/null 2>&1 || true
	rm -rf "$bin" "$bin.json" "$bin.peak" "$bin.stop" "$bodies"
}
trap cleanup EXIT
cleanup

mkdir -p "$root/dist" "$bodies"
(cd "$root" && CGO_ENABLED=0 go build -o "$bin" ./lb/bench)
docker network create $p >/dev/null
docker run -d --name $p-backend --network $p --network-alias backend --cpuset-cpus "${BACKEND_CPUS:-6-7}" nginx:1.27-alpine >/dev/null
docker run -d --name $p-lb --network $p --network-alias lb --cpuset-cpus "${PROXY_CPUS:-2-3}" \
	-v $p-admin:/run/docktrine-lb "$image" >/dev/null
sleep 2
cgroup="/sys/fs/cgroup/system.slice/docker-$(docker inspect -f '{{.Id}}' $p-lb).scope"

tool() { # tool [ENV=VALUE...] -- ARGS...
	local env=()
	while [ "$1" != "--" ]; do env+=(-e "$1"); shift; done
	shift
	docker run --rm --network $p "${env[@]}" -v "$bin:/bench:ro" -v $p-admin:/run/docktrine-lb busybox:1.37 /bench "$@"
}
apply() { # apply ROUTES [ENV=VALUE...]
	tool "${@:2}" -- apply -routes "$1"
	sleep 1
}
load() { # load OHA-ARGS...
	docker run --rm --name $p-oha --network $p --cpuset-cpus "${CLIENT_CPUS:-8-9}" -v "$bodies:/bodies:ro" "$oha" \
		--no-tui --insecure --output-format json --connect-to bench.test:443:lb:443 "$@"
}
# cpu: microseconds of CPU docktrine-lb has used
cpu() { awk '/^usage_usec/ { print $2 }' "$cgroup/cpu.stat"; }
# anon: its anonymous memory (the heap and stacks, not the page cache), MiB
anon() { awk '/^anon / { printf "%.1f", $2 / 1048576 }' "$cgroup/memory.stat"; }
heap() { tool -- heap | awk '{ printf "heap %.1f MiB, resident %.1f MiB", $1 / 1048576, $2 / 1048576 }'; }

echo "== Added latency: GETs, $duration s a run, ${RATE:-2000} req/s, 64 connections"
url="https://bench.test/products?id=42&colour=navy&q=blue+shirt"
apply 1 >/dev/null
load -z 5s -c 64 "$url" >/dev/null # warm
for i in $(seq "${ROUNDS:-4}"); do
	order=(off detect)
	[ $((i % 2)) = 0 ] || order=(detect off)
	for mode in "${order[@]}"; do
		if [ "$mode" = off ]; then apply 1 >/dev/null; else apply 1 WAF=detect >/dev/null; fi
		before="$(cpu)"
		load -z "${duration}s" -c 64 -q "${RATE:-2000}" "$url" >"$bin.json"
		jq -r --arg m "$mode" --argjson us "$(($(cpu) - before))" '[$m, .summary.requestsPerSec, .latencyPercentiles.p50 * 1000, .latencyPercentiles.p99 * 1000, $us / ([.statusCodeDistribution[]] | add)] | @tsv' "$bin.json"
	done
done | awk -F'\t' '{ printf "%s\t%d req/s\tp50 %.2f ms\tp99 %.2f ms\t%.1f us CPU a request\n", $1, $2, $3, $4, $5
	n[$1]++; a[$1] += $3; b[$1] += $4; u[$1] += $5 }
	END { for (m in n) printf "mean %s: p50 %.3f ms, p99 %.2f ms, %.1f us CPU a request\n", m, a[m] / n[m], b[m] / n[m], u[m] / n[m]
	printf "added: p50 %+.3f ms, p99 %+.2f ms, %+.1f us CPU a request\n", a["detect"] / n["detect"] - a["off"] / n["off"], b["detect"] / n["detect"] - b["off"] / n["off"], u["detect"] / n["detect"] - u["off"] / n["off"] }'
echo "events: $(tool -- events)"

echo "== Memory per distinct WAF"
for routes in 1 11 21; do
	apply "$routes" >/dev/null
	sleep 3
	echo "$routes routes, no firewall: $(heap), anon $(anon) MiB"
	start=$(date +%s%N)
	apply "$routes" WAF=detect WAF_DISTINCT=1 >/dev/null
	echo "$routes routes, a WAF each: loaded in $(((($(date +%s%N) - start) / 1000000) - 1000)) ms"
	sleep 3
	echo "$routes routes, a WAF each: $(heap), anon $(anon) MiB"
done

echo "== Bodies, ${INFLIGHT:-16} in flight, $duration s a run"
for kib in ${SIZES:-16 64 256 1024 8192}; do
	size=$((kib * 1024))
	# JSON: an API's list of records. Multipart: one file of random bytes.
	python3 -I -c '
import json, sys
size = int(sys.argv[1]); out = []; n = 0
while True:
    r = {"id": n, "name": "item %d" % n, "price": n * 3 + 0.99, "tags": ["blue", "cotton"], "note": "Ships in two days, gift wrap available."}
    s = json.dumps(r)
    if n and 2 + sum(len(x) + 1 for x in out) + len(s) > size: break
    out.append(s); n += 1
open(sys.argv[2], "w").write("[" + ",".join(out) + "]")
' "$size" "$bodies/body.json"
	{
		printf -- '--bench\r\nContent-Disposition: form-data; name="file"; filename="photo.jpg"\r\nContent-Type: image/jpeg\r\n\r\n'
		head -c "$((size - 160))" /dev/urandom
		printf -- '\r\n--bench--\r\n'
	} >"$bodies/body.multipart"
	for kind in json multipart; do
		ct=application/json
		[ $kind = json ] || ct="multipart/form-data; boundary=bench"
		bytes=$(stat -c %s "$bodies/body.$kind")
		for mode in off detect; do
			if [ "$mode" = off ]; then apply 1 >/dev/null; else apply 1 WAF=detect WAF_BODY_LIMIT=$((bytes + 1)) >/dev/null; fi
			sleep 2
			base="$(anon)"
			# Sample memory while the load runs; keep the highest
			(peak=0; while [ ! -e "$bin.stop" ]; do
				a="$(awk '/^anon / { print $2 }' "$cgroup/memory.stat")"
				[ "$a" -le "$peak" ] || peak=$a
				sleep 0.05
			done; echo "$peak" >"$bin.peak") &
			sampler=$!
			before="$(cpu)"
			load -z "${duration}s" -c "${INFLIGHT:-16}" -m POST -T "$ct" -D "/bodies/body.$kind" https://bench.test/ >"$bin.json"
			used=$(($(cpu) - before))
			touch "$bin.stop"
			wait $sampler
			rm -f "$bin.stop"
			jq -r --arg w "$kind $kib KiB $mode" --argjson us "$used" --argjson base "$base" --argjson peak "$(cat "$bin.peak")" \
				'"\($w): \(.summary.requestsPerSec | floor) req/s, p50 \(.latencyPercentiles.p50 * 1000 * 100 | floor / 100) ms, \($us / ([.statusCodeDistribution[]] | add) | floor) us CPU a request, memory \($base) MiB at rest, \($peak / 1048576 * 10 | floor / 10) MiB at most, statuses \(.statusCodeDistribution)"' "$bin.json"
		done
	done
done
echo "events: $(tool -- events)"
