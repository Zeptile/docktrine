#!/usr/bin/env bash
# Tests sandbox: gvisor: installs gVisor with install-node.sh, deploys an
# app, a stack and something that doesn't run in it through Docktrine's API,
# and looks from inside the containers.
#
#   scripts/test-sandbox.sh                   # builds both images first
#   scripts/test-sandbox.sh IMAGE WG_IMAGE    # tests images that already exist
#
# Docktrine and the apps run on a throwaway node, Docker in a container
# (docker:dind) that this script starts and removes. It touches nothing else
# on this machine. NODE is the container's name. gVisor needs a kernel with
# 4 KB pages, which some arm64 machines don't have.
set -euo pipefail
cd "$(dirname "$0")/.."

[ "$(getconf PAGESIZE)" = 4096 ] || { echo "gVisor doesn't run on this machine: its kernel's pages aren't 4 KB" >&2; exit 1; }
node="${NODE:-docktrine-sandbox-test}"
image="${1:-}" agent="${2:-}"
if [ -z "$image" ]; then
	image=docktrine:sandbox-test agent=docktrine-wg:sandbox-test
	docker build -q -t "$image" .
	docker build -q -f wg/Dockerfile -t "$agent" .
fi
busybox=busybox:1.37

tmp="$(mktemp -d)"
trap 'docker rm -fv "$node" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
docker run -d --privileged --name "$node" -e DOCKER_TLS_CERTDIR= -p 127.0.0.1::3000 docker:dind >/dev/null
on() { docker exec -i "$node" "$@"; }
dockerUp() {
	for i in $(seq 61); do
		on docker version >/dev/null 2>&1 && return
		[ "$i" = 61 ] && { docker logs --tail 20 "$node" >&2; exit 1; }
		sleep 1
	done
}
dockerUp
docker image inspect "$busybox" >/dev/null 2>&1 || docker pull -q "$busybox"
docker save "$image" "$agent" "$busybox" | on docker load -q

limits=(--cap-drop ALL --security-opt no-new-privileges --pids-limit 4096)
for c in CHOWN DAC_OVERRIDE FOWNER KILL SETGID SETUID; do limits+=(--cap-add $c); done
on docker run -d --name docktrine --restart unless-stopped -p 3000:3000 -e DOCKTRINE_WG_IMAGE="$agent" "${limits[@]}" \
	-v /data:/app/data -v /var/run/docker.sock:/var/run/docker.sock "$image" >/dev/null
up() {
	url="http://$(docker port "$node" 3000/tcp)/api"
	for i in $(seq 61); do
		curl -fsS "$url/version" >/dev/null 2>&1 && return
		[ "$i" = 61 ] && { on docker logs --tail 20 docktrine >&2; exit 1; }
		sleep 1
	done
}
up
key="$(on docker exec docktrine cat data/initial-api-key)"

api() { # METHOD PATH [BODY]: the answer, then its status on a line of its own
	curl -sS -w '\n%{http_code}' -X "$1" -H "X-API-Key: $key" -H 'Content-Type: application/json' ${3:+--data-binary "$3"} "$url$2"
}
ok() { echo "ok    $1"; }
bad() { echo "FAIL  $1" >&2; touch "$tmp/failed"; }
expect() { # WHAT OUTPUT PATTERN
	if grep -q -- "$3" <<<"$2"; then ok "$1"; else bad "$1: no \"$3\" in: $2"; fi
}
same() { # WHAT GOT WANT
	if [ "$2" = "$3" ]; then ok "$1: $2"; else bad "$1: $2, want $3"; fi
}
deploy() { # SPEC: how it ended, and its log
	local id out=
	id="$(api POST /deployments "$1" | head -n -1 | jq -r .id)"
	for _ in $(seq 240); do
		out="$(api GET "/deployments/$id" | head -n -1)"
		case "$(jq -r .status <<<"$out")" in succeeded | failed) break ;; esac
		sleep 0.5
	done
	jq -r '.status, .message, .log' <<<"$out"
}
id() { on docker ps -aq --no-trunc --filter "label=docktrine.app=$1" ${2:+--filter "label=com.docker.compose.service=$2"}; }
spec() { # APP COMMAND SECURITY [MORE]
	jq -n --arg app "$1" --arg i "$busybox" --arg w "$2" --argjson s "$3" --argjson m "${4:-{\}}" \
		'{app: $app, environment: "prod", node: "local", image: $i, command: ["sh", "-c", $w], security: $s} + $m'
}
stack() { # APP COMPOSE SECURITY
	jq -n --arg app "$1" --arg c "$2" --argjson s "$3" '{app: $app, environment: "prod", node: "local", compose: $c, security: $s}'
}
kernel() { on docker exec "$1" cat /proc/version | grep -q gvisor && echo gvisor || echo node; }
# From another container on the environment's network
get() { on docker run --rm --network "$1" "$busybox" wget -T 5 -qO- "$2" 2>&1; }
page='mkdir -p /tmp/w && echo here > /tmp/w/index.html && exec httpd -f -p 8080 -h /tmp/w'
gvisor='{"sandbox":"gvisor"}'

# Without gVisor
out="$(api POST /launch/preflight '{"node":"local","app":"web","environment":"prod","security":{"sandbox":"gvisor"}}')"
expect "preflight: the node hasn't got it" "$out" '"id":"sandbox","status":"failed"'
expect "a deploy is refused" "$(deploy "$(spec web "$page" "$gvisor")")" "local can't run it in gVisor.*--with-gvisor"
same "and leaves nothing" "$(id web)" ""

on apk add -q bash curl zstd
on sh -c 'mkdir -p /etc/docker; echo "{\"debug\": false, \"labels\": [\"kept=yes\"]}" > /etc/docker/daemon.json'
docker cp -q scripts/install-node.sh "$node:/install-node.sh"
out="$(on bash /install-node.sh --with-gvisor 2>&1)" || true
expect "install-node.sh --with-gvisor" "$out" "✓ gVisor [0-9.]* is installed"
expect "daemon.json keeps the rest" "$(on cat /etc/docker/daemon.json)" "kept=yes"
expect "again does nothing new" "$(on bash /install-node.sh --with-gvisor 2>&1)" "✓ gVisor"
expect "preflight: now it has" "$(api POST /launch/preflight '{"node":"local","app":"web","environment":"prod","security":{"sandbox":"gvisor"}}')" '"id":"sandbox","status":"ok"'

# An app, strict too
web() {
	out="$(deploy "$(spec web "$page" '{"profile":"strict","user":"1000","sandbox":"gvisor"}' '{"port":8080,"healthcheck":"/","volumes":["data:/data"]}')")"
	expect "web: deployed" "$out" ^succeeded
	expect "web: its log says so" "$out" "Security profile: strict, as user 1000, in gVisor"
	local c; c="$(id web)"
	same "web: its kernel" "$(kernel "$c")" gvisor
	same "web: limits, from inside" "$(on docker exec "$c" sh -c 'grep -E "CapBnd|NoNewPrivs" /proc/self/status | cut -f2 | tr "\n" " "; id -u; touch /x 2>/dev/null && echo writes' | tr '\n' ' ')" "0000000000000000 1 1000 "
	same "web: answers" "$(get docktrine-web-prod "http://web-prod-$(on docker inspect -f '{{index .Config.Labels "docktrine.deployment"}}' "$c"):8080")" here
	expect "web: public names" "$(on docker exec "$c" nslookup example.com 2>&1)" "^Name:.*example.com"
	expect "web: it can't change its resolv.conf" "$(on docker exec -u 0 "$c" sh -c 'echo x >> /etc/resolv.conf' 2>&1)" "Read-only"
	expect "web: out of gVisor" "$(deploy "$(spec web "$page" '"default"' '{"port":8080,"volumes":["data:/data"]}')")" ^succeeded
	same "web: its kernel then" "$(kernel "$(id web)")" node
	same "web: its resolver is gone" "$(on docker ps -aq --filter name=docktrine-web-prod-resolver)" ""
}

ask() { on docker exec "$(id shop "$1")" wget -T 5 -qO- "http://$2:8080" 2>&1; } # FROM TO
names() { # WHEN
	for p in "web api" "api web" "job web"; do same "stack$1: ${p% *} asks ${p#* }" "$(ask "${p% *}" "${p#* }")" here; done
}
compose="services:
  web: {image: $busybox, command: [sh, -c, '$page'], networks: [front, default], restart: always}
  api: {image: $busybox, command: [sh, -c, '$page'], restart: always}
  job: {image: $busybox, command: [sleep, infinity], restart: always}
networks: {front: {}}"
stacked() {
	out="$(deploy "$(stack shop "$compose" '{"sandbox":"gvisor","services":{"job":{"sandbox":"none"}}}')")"
	expect "stack: deployed" "$out" ^succeeded
	for s in web:gvisor api:gvisor job:node; do same "stack: ${s%:*}'s kernel" "$(kernel "$(id shop "${s%:*}")")" "${s#*:}"; done
	names ""
	expect "stack: public names" "$(on docker exec "$(id shop api)" nslookup example.com 2>&1)" "^Name:.*example.com"
	expect "stack: unknown names" "$(on docker exec "$(id shop api)" nslookup nothing.invalid 2>&1)" "NXDOMAIN"

	api POST /apps/shop/prod/quarantine '{}' >/dev/null
	for _ in $(seq 40); do grep -q '"complete":true' <<<"$(api GET /apps/shop/prod/quarantine)" && break; sleep 0.25; done
	expect "stack: let go of from quarantine" "$(api POST /apps/shop/prod/quarantine/lift '{"how":"resume"}')" '"quarantined":false'
	sleep 1
	names " after it"
}

# The compose file's own runtime:, with the docker profile
own() {
	out="$(deploy "$(stack own "services: {a: {image: $busybox, runtime: runsc, command: [sleep, infinity]}, b: {image: $busybox, command: [sleep, infinity]}}" '"docker"')")"
	expect "runtime: runsc: deployed" "$out" ^succeeded
	same "runtime: runsc: kernels" "$(kernel "$(id own a)") $(kernel "$(id own b)")" "gvisor node"
	expect "runtime: runsc: names" "$(on docker exec "$(id own a)" nslookup -type=a b. 2>&1)" "^Name:.*b"
	expect "with the node's network it's refused" "$(deploy "$(stack bad "services: {a: {image: $busybox, network_mode: host, command: [sleep, infinity]}}" "$gvisor")")" "can't run in gVisor with network_mode: host"
}

# Something that reads what only Linux has
needs='test -e /proc/kallsyms || { echo "needs a real kernel"; exit 3; }; exec sleep infinity'
unfit() {
	expect "unfit: runs without" "$(deploy "$(spec unfit "$needs" '"default"')")" ^succeeded
	local before; before="$(id unfit)"
	out="$(deploy "$(spec unfit "$needs" "$gvisor")")"
	expect "unfit: fails in it" "$out" ^failed
	expect "unfit: says why it may be" "$out" "It runs in gVisor, which doesn't have everything"
	expect "unfit: its own words" "$out" "| needs a real kernel"
	same "unfit: the old one stays" "$(id unfit)" "$before"
}

# Every case in full even when one goes wrong
cases=(web stacked own unfit)
for c in "${cases[@]}"; do (set +e; "$c") >"$tmp/$c" 2>&1 & done
wait
for c in "${cases[@]}"; do cat "$tmp/$c"; done

# The checks of what runs (container-checks) know what's in gVisor
looser() { api GET /nodes/local/container-checks | head -n -1 | jq -r '[.error // empty, (.containers[] | select(.status != "foreign") | "\(.service) \(.more | join(", "))")] | join("; ")'; }
same "all run as deployed" "$(looser)" ""
c="$(id own a)"
mapfile -t labels < <(on docker inspect "$c" | jq -r '.[0].Config.Labels | to_entries[] | "--label=\(.key)=\(.value)"')
on docker rm -f "$c" >/dev/null
on docker run -d --name own-a "${labels[@]}" "$busybox" sleep infinity >/dev/null
same "one put on the node's kernel" "$(looser)" "a isn't in gVisor"

# The node restarts: names still work, at the same address
docker restart -t 20 "$node" >/dev/null
dockerUp
up
sleep 3
names " after the node restarts"
expect "destroyed" "$(api DELETE "/apps/shop/prod?purge=true")" '^200$'
same "with its resolver and network" "$(on docker ps -aq --filter name=docktrine-shop-prod)$(on docker network ls -q --filter name=docktrine-shop-prod)" ""

[ ! -e "$tmp/failed" ] && echo PASS || exit 1
