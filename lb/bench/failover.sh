#!/usr/bin/env bash
# The failover drill: a gateway and three nodes as docker:dind containers,
# an app with three replicas, and requests from outside while nodes die and
# versions change. Results go in docs/lb-benchmark.md ("Replicas") by hand.
#
#   lb/bench/failover.sh up              # install the gateway, join n1-n3
#   lb/bench/failover.sh run             # the drill, about 4 minutes
#   lb/bench/failover.sh down            # remove everything it made
#   lb/bench/failover.sh api GET /apps   # call the gateway's API
#
# `up` uses docktrine, docktrine-lb and docktrine-wg images tagged TAG that
# are on this machine already (docs/releasing.md builds them). The gateway
# is installed with scripts/install-server.sh and the nodes join with the
# join script, over WireGuard.
#
# The client runs on this machine, outside the gateway's Docker. Everything
# it makes is named lb-drill-*. Needs Docker, Go, jq, openssl, curl, and the
# kernel's WireGuard.
#
# Settings (environment): TAG (v0.2.99), CLIENTS (4), RATE (requests a
# second in total; 0, the default, is as fast as it goes), KEEP=1 (keep
# connections alive; by default every request makes a new one), GATEWAY_CPUS
# (2-3), NODE_CPUS (4-7), CLIENT_CPUS (8-9), V1 and V2 (the app's two
# versions, images that are on this machine), OUT (dist/lb-bench-results).
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
tag="${TAG:-v0.2.99}"
v1="${V1:-nginx:1.27-alpine}"
v2="${V2:-nginx:alpine}"
out="${OUT:-$root/dist/lb-bench-results}"
p=lb-drill
gw=172.31.97.10
host=app.drill.test

say() { printf '\n== %s  %s\n' "$(date +%T)" "$*" >&2; }
on() { docker exec -i "$p-$1" "${@:2}"; }

# api METHOD PATH [JSON]
api() {
	local key body
	key="$(on gw docker exec docktrine cat /app/data/initial-api-key | tr -d '[:space:]')"
	body="$(curl -sS --fail-with-body -X "$1" -H "X-API-Key: $key" -H 'Content-Type: application/json' \
		"http://$gw:3000/api$2" ${3:+-d "$3"})" || { printf '%s %s: %s\n' "$1" "$2" "$body" >&2; return 1; }
	printf '%s\n' "$body"
}

# until_ok SECONDS COMMAND...: try every half second
until_ok() {
	local end=$((SECONDS + $1))
	shift
	until "$@" >/dev/null 2>&1; do
		[ $SECONDS -lt $end ] || { echo "timed out: $*" >&2; return 1; }
		sleep 0.5
	done
}

load_images() { # load_images CONTAINER IMAGE...
	docker save "${@:2}" | docker exec -i "$p-$1" docker load -q >/dev/null
}

machine() { # machine NAME IP CPUS
	docker volume create "$p-$1" >/dev/null
	docker run -d --privileged --dns 1.1.1.1 --name "$p-$1" --hostname "$1" --network $p --ip "$2" \
		--cpuset-cpus "$3" -v "$p-$1:/var/lib/docker" docker:dind >/dev/null
	until_ok 60 docker exec "$p-$1" docker info
	on "$1" apk add -q bash curl openssh shadow iptables
}

up() {
	docker network create --subnet 172.31.97.0/24 $p >/dev/null
	say "The gateway ($tag)"
	machine gw $gw "${GATEWAY_CPUS:-2-3}"
	local i
	for i in docktrine docktrine-lb docktrine-wg; do load_images gw "ghcr.io/zeptile/$i:$tag"; done
	docker cp -q "$root/scripts/install-server.sh" $p-gw:/root/install.sh
	on gw bash /root/install.sh --version "$tag" --url "http://$gw:3000" --public \
		--wireguard-endpoint $gw --no-auto-update -y
	until_ok 120 api GET /lb/status

	# A certificate of our own, so nothing asks Let's Encrypt for *.test
	local pem id
	pem="$(mktemp -d)"
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 30 -subj /CN=drill.test \
		-addext 'subjectAltName=DNS:*.drill.test' -keyout "$pem/key" -out "$pem/crt" 2>/dev/null
	id="$(api POST /lb/certificates "$(jq -n --rawfile c "$pem/crt" --rawfile k "$pem/key" \
		'{name: "drill", cert_pem: $c, key_pem: $k}')" | jq .id)"
	rm -r "$pem"
	api PATCH /lb/settings "{\"default_certificate_id\": $id}" >/dev/null

	local n command
	for n in 1 2 3; do
		say "n$n joins"
		machine "n$n" 172.31.97.2$n "${NODE_CPUS:-4-7}"
		load_images "n$n" "ghcr.io/zeptile/docktrine-wg:$tag" "$v1" "$v2"
		# Alpine's sshd refuses a locked account
		on "n$n" sh -c 'useradd -m -s /bin/bash docktrine && usermod -p "*" docktrine'
		command="$(api POST /joins "{\"name\": \"n$n\"}" | jq -r .command)"
		on "n$n" bash -c "curl -fsSL $(grep -o 'http[^ |]*' <<<"$command" | head -1) | bash -s -- -y"
	done
	say "Waiting for the nodes' handshakes"
	until_ok 120 members_up 5 # the gateway, Docktrine and the nodes
	say "Up: http://$gw:3000, key $(on gw docker exec docktrine cat /app/data/initial-api-key)"
}

members_up() { # members_up N: N members of the WireGuard network are up
	[ "$(api GET /network | jq '[.members[] | select(.status == "up")] | length')" -ge "$1" ]
}

# deployed ID: wait for a deployment, print how long it took, fail if it did
deployed() {
	local d status
	[ -n "$1" ] || return 1
	while :; do
		d="$(api GET "/deployments/$1")"
		status="$(jq -r .status <<<"$d")"
		case "$status" in
		succeeded) break ;;
		failed) jq -r '.log // .error' <<<"$d" >&2; return 1 ;;
		esac
		sleep 0.5
	done
}

deploy() { # deploy IMAGE REPLICAS
	api POST /deployments "$(jq -n --arg i "$1" --argjson r "$2" --arg h "$host" '{app: "drill", environment: "prod",
		image: $i, replicas: $r, hostnames: [$h], port: 80, healthcheck: "/"}')" | jq -r .id
}

replicas() { api GET /apps/drill/prod | jq -c '(.environment // .).replica_list | map({ordinal, server, state, health})'; }
healthy() { # healthy N: N replicas running and healthy
	[ "$(replicas | jq '[.[] | select(.state == "running" and .health == "healthy")] | length')" -ge "$1" ]
}

run() {
	mkdir -p "$out"
	local tool="$out/load-tool" id res="$out/failover.jsonl" errs="$out/failover-errors.log"
	(cd "$root" && go build -o "$tool" ./lb/bench)
	say "$v1 with 3 replicas"
	id="$(deploy "$v1" 3)"
	deployed "$id"
	until_ok 90 healthy 3
	replicas >&2

	coproc LOAD { exec taskset -c "${CLIENT_CPUS:-8-9}" "$tool" load -url "https://$host/" -connect $gw:443 \
		-c "${CLIENTS:-4}" -q "${RATE:-0}" ${KEEP:+-keep} >"$res" 2>"$errs"; }
	local to=${LOAD[1]} pid=$LOAD_PID
	phase() { say "$1"; echo "$1" >&"$to"; }
	sleep 3 # connections warm, not counted in the steady phase

	phase "steady, 3 replicas"; sleep 30
	phase "rolling deploy"; id="$(deploy "$v2" 3)"; deployed "$id"
	phase "after the deploy"; sleep 10
	phase "rollback"; id="$(api POST /apps/drill/prod/rollback '{}' | jq -r .id)"; deployed "$id"
	phase "after the rollback"; sleep 10
	phase "n2 killed, first 15 s"; docker kill $p-n2 >/dev/null; sleep 15
	phase "n2 gone, 2 replicas"; sleep 45
	phase "n2 starts again"; docker start $p-n2 >/dev/null
	until_ok 60 docker exec $p-n2 docker info
	on n2 /usr/sbin/sshd
	until_ok 300 healthy 3
	phase "steady again, 3 replicas"; sleep 15
	eval "exec $to>&-"
	wait "$pid"
	rm -f "$tool"

	say "Results ($res; every failure in $errs)"
	jq -r 'select(.phase != "start") | [.phase, (.seconds | round), .requests, .rps, .failed, .p50_ms, .p99_ms, .max_ms] | @tsv' "$res" |
		{ printf 'phase\tseconds\trequests\trps\tfailed\tp50\tp99\tmax\n'; cat; } | column -t -s "$(printf '\t')"
}

down() {
	docker rm -f $p-gw $p-n1 $p-n2 $p-n3 >/dev/null 2>&1 || true
	docker volume rm $p-gw $p-n1 $p-n2 $p-n3 >/dev/null 2>&1 || true
	docker network rm $p >/dev/null 2>&1 || true
}

case "${1:-}" in
up | run | down) "$1" ;;
api) api "${@:2}" ;;
*) sed -n '2,/^set -/p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 1 ;;
esac
