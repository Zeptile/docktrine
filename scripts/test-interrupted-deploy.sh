#!/usr/bin/env bash
# Tests a deploy after one that was cut off: Docktrine restarts while compose
# replaces a stack's containers, and the next deploy has to get it running.
#
#   scripts/test-interrupted-deploy.sh            # builds docktrine:interrupted-deploy-test first
#   scripts/test-interrupted-deploy.sh IMAGE      # tests an image that already exists
#
# Docktrine and the stacks run on a throwaway node, Docker in a container
# (docker:dind) that this script starts and removes. It touches nothing else
# on this machine. NODE is the container's name.
set -euo pipefail
cd "$(dirname "$0")/.."

node="${NODE:-docktrine-interrupted-deploy-test}"
image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine:interrupted-deploy-test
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
up() {
	for i in $(seq 61); do
		curl -fsS "$url/version" >/dev/null 2>&1 && return
		[ "$i" = 61 ] && { on docker logs --tail 20 docktrine >&2; exit 1; }
		sleep 1
	done
}
up
key="$(on docker exec docktrine cat data/initial-api-key)"

api() { # METHOD PATH [BODY on stdin]
	curl -sS --retry 20 --retry-delay 1 --retry-all-errors -X "$1" -H "X-API-Key: $key" -H 'Content-Type: application/json' ${3:+--data-binary @-} "$url$2"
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
start() { # APP VERSION: the deployment
	# It doesn't stop when asked to, so replacing it takes 10 seconds
	jq -n --arg app "$1" --arg c "services:
  web: {image: $busybox, init: true, command: sleep 1000000, environment: {V: '$2'}}
  worker: {image: $busybox, command: [sh, -c, 'while :; do sleep 1; done'], environment: {V: '$2'}, volumes: [/data]}" \
		'{app: $app, environment: "prod", node: "local", compose: $c}' | api POST /deployments body
}
expect() { # WHAT OUTPUT PATTERN
	if grep -q -- "$3" <<<"$2"; then ok "$1"; else bad "$1: no \"$3\" in: $2"; fi
}
names() { on docker ps "${@:2}" --filter "label=com.docker.compose.project=$1-prod" --format '{{.Names}}' | sort | xargs; }
worker() { on docker ps -q --filter "label=com.docker.compose.project=$1-prod" --filter label=com.docker.compose.service=worker; }
half() { on docker ps -aq --filter "label=com.docker.compose.project=$1-prod" --filter status=created --filter 'name=^/?[0-9a-f]{12}_.*worker'; }

# both: the old worker is still there. gone: it was removed already
for app in both gone; do
	expect "$app: deployed" "$(ended "$(start $app 1)")" "^succeeded"
	on docker exec "$(worker $app)" sh -c 'echo kept > /data/x'
done
old="$(worker gone)"
start both 2 >/dev/null
start gone 2 >/dev/null
for _ in $(seq 100); do
	[ -n "$(half both)" ] && [ -n "$(half gone)" ] && break
	sleep 0.1
done
on docker restart -t 1 docktrine >/dev/null
up
for app in both gone; do
	if [ -n "$(half $app)" ]; then ok "$app: cut off halfway"; else bad "$app: wasn't cut off halfway: $(names $app -a)"; fi
done
on docker rm -f "$old" >/dev/null

check() { # APP
	local out
	out="$(ended "$(start "$1" 2)")"
	expect "$1: the next deploy succeeds" "$out" "^succeeded"
	if [ "$(names "$1" | wc -w)" = 2 ] && [ "$(names "$1" -a)" = "$(names "$1")" ]; then ok "$1: both run, and nothing is left"; else bad "$1: $(names "$1" -a), of which run: $(names "$1")"; fi
	expect "$1: with its new settings" "$(on docker exec "$(worker "$1")" env)" '^V=2$'
	expect "$1: and its anonymous volume" "$(on docker exec "$(worker "$1")" cat /data/x)" '^kept$'
	[ "$1" != both ] || expect "$1: the log says so" "$out" "left by a deploy that was cut off"
}
(check both; exit $failed) &
both=$!
check gone
wait "$both" || failed=1
[ "$failed" = 0 ] && echo PASS
exit "$failed"
