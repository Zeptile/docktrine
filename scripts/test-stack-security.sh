#!/usr/bin/env bash
# Tests the security profiles of compose apps: deploys stacks through
# Docktrine's API and reads the limits from inside their containers.
#
#   scripts/test-stack-security.sh            # builds docktrine:stack-security-test first
#   scripts/test-stack-security.sh IMAGE      # tests an image that already exists
#
# Docktrine and the stacks run on a throwaway node, Docker in a container
# (docker:dind) that this script starts and removes. It touches nothing else
# on this machine. NODE is the container's name.
set -euo pipefail
cd "$(dirname "$0")/.."

node="${NODE:-docktrine-stack-security-test}"
image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine:stack-security-test
	docker build -q -t "$image" .
fi
busybox=busybox:1.37

trap 'docker rm -fv "$node" >/dev/null 2>&1 || true' EXIT
docker run -d --privileged --name "$node" -e DOCKER_TLS_CERTDIR= -p 127.0.0.1::3000 docker:dind >/dev/null
for i in $(seq 61); do
	docker exec "$node" docker version >/dev/null 2>&1 && break
	[ "$i" = 61 ] && { docker logs --tail 20 "$node" >&2; exit 1; }
	sleep 1
done
docker image inspect "$busybox" >/dev/null 2>&1 || docker pull -q "$busybox"
docker save "$image" "$busybox" | docker exec -i "$node" docker load -q

on() { docker exec -i "$node" "$@"; }
# With the limits of deploy/docker-compose.yml
limits=(--cap-drop ALL --security-opt no-new-privileges --pids-limit 4096)
for c in CHOWN DAC_OVERRIDE FOWNER KILL SETGID SETUID; do limits+=(--cap-add $c); done
url="http://$(docker port "$node" 3000/tcp)/api"
on docker run -d --name docktrine -p 3000:3000 "${limits[@]}" -v /data:/app/data -v /var/run/docker.sock:/var/run/docker.sock "$image" >/dev/null
for i in $(seq 61); do
	curl -fsS "$url/version" >/dev/null 2>&1 && break
	[ "$i" = 61 ] && { on docker logs --tail 20 docktrine >&2; exit 1; }
	sleep 1
done
key="$(on docker exec docktrine cat data/initial-api-key)"

api() { # METHOD PATH [BODY on stdin]
	curl -sS -X "$1" -H "X-API-Key: $key" -H 'Content-Type: application/json' ${3:+--data-binary @-} "$url$2"
}
failed=0
ok() { echo "ok    $1"; }
bad() { echo "FAIL  $1" >&2; failed=1; }

# Waits for the deployment in $1, and prints how it ended and its log
ended() {
	local id out
	id="$(jq -r '.id // empty' <<<"$1")"
	[ -n "$id" ] || { echo "refused: $1"; return; }
	for _ in $(seq 120); do
		out="$(api GET "/deployments/$id")"
		case "$(jq -r .status <<<"$out")" in succeeded | failed) break ;; esac
		sleep 1
	done
	jq -r '.status, .message, .log, "deployment \(.id)"' <<<"$out"
}
deploy() { # APP SECURITY(JSON or null) COMPOSE
	ended "$(jq -n --arg app "$1" --argjson s "$2" --arg c "$3" \
		'{app: $app, environment: "prod", node: "local", compose: $c} + (if $s then {security: $s} else {} end)' |
		api POST /deployments body)"
}
expect() { # WHAT OUTPUT PATTERN
	if grep -q -- "$3" <<<"$2"; then ok "$1"; else bad "$1: no \"$3\" in: $2"; fi
}
inside() { on docker exec "$1" sh -c "$2" 2>&1; }
# Capabilities it could have, new privileges, processes, user, and a write
limitsOf() {
	inside "$1" 'grep -E "CapBnd|NoNewPrivs" /proc/self/status | cut -f2 | tr "\n" " "
		cat /sys/fs/cgroup/pids.max | tr "\n" " "; id -u | tr "\n" " "
		touch /x 2>/dev/null && echo writes || echo read-only'
}
has() { # WHAT CONTAINER WANT
	local got; got="$(limitsOf "$2" || true)"
	if [ "$got" = "$3" ]; then ok "$1: $got"; else bad "$1: $got, want $3"; fi
}
ids() { on docker ps -q --no-trunc --filter "label=com.docker.compose.project=$1" | sort; }

# Docker's capabilities, and those without NET_RAW
all=00000000a80425fb most=00000000a80405fb none=0000000000000000

service="image: $busybox, pull_policy: missing, init: true, command: sleep 1000000"
shop="services:
  web: {$service}
  db: {$service, deploy: {resources: {limits: {memory: 64M}}}}
  few: {$service, cap_drop: [ALL], cap_add: [CHOWN], deploy: {resources: {limits: {pids: 50}}}}
  raw: {$service, cap_drop: [NET_RAW], cap_add: [NET_RAW], pids_limit: 3000}
  old: {$service}
"

shop() {
	out="$(deploy shop null "$shop")"
	expect "a new stack deploys" "$out" "^succeeded"
	expect "its log says the profile" "$out" "Security profile: default"
	expect "and what the file asks for beyond it" "$out" "gives raw more than the default profile does: it may have 3000 processes, adds NET_RAW"
	has "a new stack has default" shop-prod-web-1 "$most 1 2048 0 writes"
	has "next to a memory limit" shop-prod-db-1 "$most 1 2048 0 writes"
	has "what the file sets that's stricter stays" shop-prod-few-1 "0000000000000001 1 50 0 writes"
	has "what's looser too, a capability both dropped and added" shop-prod-raw-1 "$all 1 3000 0 writes"
	first="$(sed -n 's/^deployment //p' <<<"$out")"

	before="$(ids shop-prod)"
	out="$(deploy shop '"strict"' "$shop")"
	expect "strict refuses an image that runs as root" "$out" "runs as root"
	out="$(deploy shop '{"profile":"strict","user":"1000"}' "${shop/web: \{/web: \{configs: [site], }configs: {site: {content: x}}")"
	expect "and a config compose would have to write" "$out" "read-only container"
	out="$(deploy shop '{"services":{"wbe":"docker"}}' "$shop")"
	expect "a service that isn't there is refused" "$out" "not a service"
	if [ "$before" = "$(ids shop-prod)" ]; then ok "none of them touched what ran"; else bad "a refused deploy replaced containers"; fi

	out="$(deploy shop "$strict" "$shop")"
	expect "strict replaces default" "$out" "^succeeded"
	strictHolds "strict" shop
	out="$(ended "$(api POST /apps/shop/prod/rollback body <<<"{\"deployment_id\":$first}")")"
	expect "a rollback to default succeeds" "$out" "^succeeded"
	has "with the profile it had" shop-prod-web-1 "$most 1 2048 0 writes"
}
strict='{"profile":"strict","user":"1000","services":{"db":{"user":"root","cap_add":["CHOWN","SETUID"],"writable":["/run"],"pids":70},"old":"docker"}}'
# What a deploy without security: runs with
kept() {
	expect "a new stack on strict deploys" "$(deploy kept "$strict" "$shop")" "^succeeded"
	expect "then one without security:" "$(deploy kept null "$shop")" "^succeeded"
	strictHolds "kept" kept
}
strictHolds() { # WHAT APP
	has "$1: a service" $2-prod-web-1 "$none 1 1024 1000 read-only"
	has "$1: one with its own settings" $2-prod-db-1 "0000000000000081 1 70 0 read-only"
	has "$1: one on docker" $2-prod-old-1 "$all 0 max 0 writes"
	expect "$1: /tmp is writable" "$(inside $2-prod-web-1 'echo x >/tmp/x && cat /tmp/x')" '^x$'
	expect "$1: and /run where it says so" "$(inside $2-prod-db-1 'echo x >/run/x && cat /run/x')" '^x$'
}

# Docker's own settings: as before, and nothing restarts for it
plain() {
	out="$(deploy plain '"docker"' "services: {web: {$service}}")"
	expect "a stack on docker deploys" "$out" "^succeeded"
	has "docker" plain-prod-web-1 "$all 0 max 0 writes"
	before="$(ids plain-prod)"
	expect "and again" "$(deploy plain null "services: {web: {$service}}")" "^succeeded"
	if [ "$before" = "$(ids plain-prod)" ]; then ok "without replacing its container"; else bad "deploying the same replaced the container"; fi
}

# They don't share anything, so side by side
(plain; exit $failed) &
plain=$!
(kept; exit $failed) &
kept=$!
shop
wait "$plain" || failed=1
wait "$kept" || failed=1
[ "$failed" = 0 ] && echo PASS
exit "$failed"
