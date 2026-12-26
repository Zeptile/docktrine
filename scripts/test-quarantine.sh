#!/usr/bin/env bash
# Tests quarantines: apps and stacks deployed through Docktrine's API are put
# in one, looked at from outside, and let go again, with a restart of the
# node in between.
#
#   scripts/test-quarantine.sh            # builds docktrine:quarantine-test first
#   scripts/test-quarantine.sh IMAGE      # tests an image that already exists
#
# Everything runs on a throwaway node, Docker in a container (docker:dind)
# that this script starts and removes. It touches nothing else on this
# machine. NODE is the container's name. Several nodes, and ones that can't be
# reached: DOCKTRINE_QUARANTINE_TEST=1 go test ./internal/deploy -run QuarantineNodes
set -euo pipefail
cd "$(dirname "$0")/.."

node="${NODE:-docktrine-quarantine-test}"
image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine:quarantine-test
	docker build -q -t "$image" .
fi
busybox=busybox:1.37

trap 'docker rm -fv "$node" >/dev/null 2>&1 || true' EXIT
# The same port after a restart
port="$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')"
docker run -d --privileged --name "$node" -e DOCKER_TLS_CERTDIR= -p "127.0.0.1:$port:3000" docker:dind >/dev/null
url="http://127.0.0.1:$port/api"
waitFor() { # WHAT COMMAND...
	local what="$1"
	shift
	for _ in $(seq 240); do
		"$@" >/dev/null 2>&1 && return
		sleep 0.25
	done
	echo "FAIL  $what doesn't come up" >&2
	exit 1
}
waitFor "the node" docker exec "$node" docker version
docker image inspect "$busybox" >/dev/null 2>&1 || docker pull -q "$busybox"
docker save "$image" "$busybox" | docker exec -i "$node" docker load -q

on() { docker exec -i "$node" "$@"; }
# With the limits of deploy/docker-compose.yml
limits=(--cap-drop ALL --security-opt no-new-privileges --pids-limit 4096)
for c in CHOWN DAC_OVERRIDE FOWNER KILL SETGID SETUID; do limits+=(--cap-add $c); done
on docker run -d --name docktrine --restart unless-stopped -p 3000:3000 "${limits[@]}" -v /data:/app/data -v /var/run/docker.sock:/var/run/docker.sock "$image" >/dev/null
waitFor Docktrine curl -fsS "$url/version"
key="$(on docker exec docktrine cat data/initial-api-key)"

api() { # METHOD PATH [BODY]: the answer, then its status
	curl -sS -X "$1" -w '\n%{http_code}' -H "X-API-Key: $key" -H 'Content-Type: application/json' ${3:+--data-binary "$3"} "$url$2"
}
failed=0
ok() { echo "ok    $1"; }
bad() { echo "FAIL  $1" >&2; failed=1; }
expect() { # WHAT OUTPUT PATTERN
	if grep -q -- "$3" <<<"$2"; then ok "$1"; else bad "$1: no \"$3\" in: $2"; fi
}
same() { # WHAT GOT WANT
	if [ "$2" = "$3" ]; then ok "$1: $2"; else bad "$1: $2, want $3"; fi
}
ended() { # ID: how a deployment ended, and its log
	local out
	for _ in $(seq 240); do
		out="$(api GET "/deployments/$1" | head -n -1)"
		case "$(jq -r .status <<<"$out")" in succeeded | failed) break ;; esac
		sleep 0.5
	done
	jq -r '.status, .message, .log' <<<"$out"
}
deploy() { # SPEC(JSON)
	ended "$(api POST /deployments "$1" | head -n -1 | jq -r .id)"
}
id() { on docker ps -aq --no-trunc --filter "label=docktrine.app=$1" --filter "label=docktrine.env=prod" ${2:+--filter "label=com.docker.compose.service=$2"}; }
state() { on docker inspect -f '{{.State.Status}} {{.HostConfig.RestartPolicy.Name}} {{range $n, $_ := .NetworkSettings.Networks}}{{$n}} {{end}}' "$1"; }
count() { on sh -c "docker cp $1:/n - | tar -xO"; }

# n is only in its memory. It writes down what it does in its volume
work='trap "echo stopped >> /data/log; exit" TERM; echo started >> /data/log; mkdir -p /w; echo here > /w/index.html; httpd -p 80 -h /w
n=0; while :; do n=$((n+1)); echo $n > /m; mv /m /n; sleep 0.2; done'
app() { # NAME PORT [HEALTHCHECK]
	jq -n --arg app "$1" --arg i "$busybox" --arg w "$work" --arg p "$2" --arg h "${3:-}" \
		'{app: $app, environment: "prod", node: "local", image: $i, port: 80, publish: [$p + ":80"], volumes: ["data:/data"], command: ["sh", "-c", $w]} + (if $h != "" then {healthcheck: $h} else {} end)'
}
stack="services:
  web: {image: $busybox, pull_policy: missing, command: [sh, -c, $(jq -n --arg w "${work//\$/\$\$}" '$w')], restart: always, ports: ['8083:80'], volumes: ['data:/data']}
  db: {image: $busybox, pull_policy: missing, init: true, command: [sleep, '1000000'], networks: {default: {aliases: [store]}}}
volumes: {data: {}}"
echo "Deploying"
out="$(deploy "$(app again 8081)" & deploy "$(app fresh 8082)" & deploy "$(jq -n --arg c "$stack" '{app: "stack", environment: "prod", node: "local", compose: $c}')" & wait)"
same "deployed" "$(grep -c '^succeeded' <<<"$out")" 3
answers() { on wget -T 2 -qO- "http://127.0.0.1:$1" 2>/dev/null || echo closed; }
same "they answer" "$(answers 8081) $(answers 8082) $(answers 8083)" "here here here"

# Put in, and looked at
declare -A was at
for a in again fresh; do was[$a]="$(state "$(id $a)")"; done
was[web]="$(state "$(id stack web)")" was[db]="$(state "$(id stack db)")"
ids="$(id again) $(id fresh) $(id stack web) $(id stack db)"
for a in again fresh stack; do
	out="$(api POST "/apps/$a/prod/quarantine" '{"reason":"a test"}')"
	expect "$a goes in quarantine" "$out" '"complete":true.*"state":"on","reason":"a test"'
done
for c in $ids; do same "held" "$(state "$c")" "paused no "; done
expect "nothing answers" "$(answers 8081) $(answers 8082) $(answers 8083)" "^closed closed closed$"
for a in again fresh; do at[$a]="$(count "$(id $a)")"; done

for r in "POST /containers/restart/$(id again)?server=local" "POST /containers/stop/$(id again)?server=local" \
	"POST /containers/start/$(id stack db)?server=local" "POST /containers/restart/$(id stack web)?server=local&pull_latest=true" \
	"POST /deployments" "POST /apps/again/prod/rollback" "POST /apps/again/prod/backups" "POST /apps/again/prod/scale" "DELETE /apps/again/prod?purge=true"; do
	body='{"replicas":1}'
	case "$r" in *deployments) body="$(app again 8081)" ;; *rollback) body="{\"deployment_id\":$(api GET /apps/again/prod | head -n -1 | jq .environment.current_deployment_id)}" ;; esac
	out="$(api ${r%% *} "${r#* }" "$body")"
	if grep -q quarantine <<<"$out" && [ "$(tail -n 1 <<<"$out")" = 409 ]; then ok "refused: ${r%%\?*}"; else bad "$r isn't refused: $out"; fi
done
api POST "/nodes/local/prune?all=true" >/dev/null
same "pruning leaves them" "$(for c in $ids; do on docker inspect -f '{{.State.Status}}' "$c"; done | sort | uniq -c | xargs)" "4 paused"

# The same containers go on
expect "it says how to lift it" "$(api POST /apps/again/prod/quarantine/lift '{}')" 'how must be'
expect "again is let go" "$(api POST /apps/again/prod/quarantine/lift '{"how":"resume"}')" '"quarantined":false'
same "as it was" "$(state "$(id again)")" "${was[again]}"
sleep 1
now="$(count "$(id again)")"
if [ "$now" -gt "${at[again]}" ] && [ "$(on docker run --rm -v again-prod-data:/d $busybox grep -c started /d/log)" = 1 ]; then
	ok "it went on from ${at[again]}: $now"
else bad "it doesn't go on from ${at[again]}: $now"; fi
same "and answers" "$(answers 8081)" here

# A deploy replaces them, and they never run again
old="$(id fresh)"
out="$(api POST /apps/fresh/prod/quarantine/lift '{"how":"deploy"}')"
expect "fresh is deployed again" "$out" '"state":"deploying"'
out="$(ended "$(head -n -1 <<<"$out" | jq -r .deployment.id)")"
expect "it succeeds" "$out" "^succeeded"
if [ "$(id fresh)" != "$old" ] && ! on docker inspect "$old" >/dev/null 2>&1; then ok "the old container is gone"; else bad "the old container is still there"; fi
same "without having run" "$(on docker run --rm -v fresh-prod-data:/d $busybox cat /d/log | xargs)" "started started"
same "the new one is like it" "$(state "$(id fresh)")" "${was[fresh]}"
for _ in $(seq 20); do
	out="$(api GET /apps/fresh/prod/quarantine)"
	grep -q '"quarantine":{' <<<"$out" || break
	sleep 0.5
done
expect "its quarantine is over" "$out" '"quarantined":false,"complete":false,"reads"'

# One that's deploying is cut short: its health check never passes
dep="$(api POST /deployments "$(app again 8081 /missing)" | head -n -1 | jq -r .id)"
for _ in $(seq 40); do
	[ "$(id again | wc -l)" = 2 ] && break
	[ "$(on docker ps -q --filter "name=again-prod-$dep" | wc -l)" = 1 ] && break
	sleep 0.25
done
api POST /apps/again/prod/quarantine '{}' >/dev/null
out="$(ended "$dep")"
expect "a running deploy is cut short" "$out" "cut short, since again/prod was put in quarantine"
for _ in $(seq 40); do
	out="$(api GET /apps/again/prod/quarantine)"
	grep -q '"complete":true' <<<"$out" && break
	sleep 0.25
done
expect "and then it's done" "$out" '"complete":true'
for c in $(id again); do expect "nothing of it runs" "$(state "$c")" "^\(paused\|exited\|created\) no $"; done

# The node restarts: Docker leaves them alone, and so does Docktrine
docker restart -t 20 "$node" >/dev/null
waitFor "Docktrine, after the restart," curl -fsS "$url/version"
sleep 2
for s in web db; do same "$s after a restart" "$(state "$(id stack $s)")" "exited no "; done
expect "Docktrine says so" "$(api GET /apps/stack/prod/quarantine)" '"complete":true.*"state":"exited","was_running":true'
expect "a restart is still refused" "$(api POST "/containers/start/$(id stack db)?server=local")" quarantine
expect "the stack is let go" "$(api POST /apps/stack/prod/quarantine/lift '{"how":"resume"}')" '"quarantined":false'
for s in web db; do same "$s is as it was" "$(state "$(id stack $s)")" "${was[$s]}"; done
expect "by its names" "$(on docker exec "$(id stack web)" nslookup -type=a store. 2>&1)" "^Name:.*store"
same "and answers" "$(answers 8083)" here
same "the other stays" "$(for c in $(id again); do state "$c"; done | grep -vc '^running')" "$(id again | wc -l)"

# What was kept is only destroyed when asked for
expect "destroying it with quarantined" "$(api DELETE "/apps/again/prod?purge=true&quarantined=true")" '^200$'
same "leaves nothing" "$(id again)" ""

[ "$failed" = 0 ] && echo PASS
exit "$failed"
