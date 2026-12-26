#!/usr/bin/env bash
# Tests the checks of what runs on a node against real containers: apps as
# they were deployed, the same ones changed by hand, and containers that
# Docktrine didn't start.
#
#   scripts/test-container-checks.sh            # builds docktrine:container-checks-test first
#   scripts/test-container-checks.sh IMAGE      # tests an image that already exists
#
# Docktrine and the apps run on a throwaway node, Docker in a container
# (docker:dind), that this script starts and removes. It touches nothing
# else on this machine. NODE is the container's name.
set -euo pipefail
cd "$(dirname "$0")/.."

node="${NODE:-docktrine-container-checks-test}"
image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine:container-checks-test
	docker build -q -t "$image" .
fi
busybox=busybox:1.37
tmp="$(mktemp -d)"
trap 'docker rm -fv "$node" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT

on() { docker exec -i "$node" "$@"; }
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
docker image inspect "$busybox" >/dev/null 2>&1 || docker pull -q "$busybox"
docker run -d --privileged --name "$node" -e DOCKER_TLS_CERTDIR= -p 127.0.0.1::3000 docker:dind >/dev/null
waitFor Docker on docker version
docker save "$image" "$busybox" | on docker load -q >/dev/null
url="http://$(docker port "$node" 3000/tcp)/api"
limits=(--cap-drop ALL --security-opt no-new-privileges --pids-limit 4096)
for c in CHOWN DAC_OVERRIDE FOWNER KILL SETGID SETUID; do limits+=(--cap-add $c); done
on docker run -d --name docktrine -p 3000:3000 "${limits[@]}" -v /data:/app/data -v /var/run/docker.sock:/var/run/docker.sock "$image" >/dev/null
waitFor Docktrine curl -fsS "$url/version"
key="$(on docker exec docktrine cat data/initial-api-key)"
api() { # METHOD PATH [JSON]
	curl -sS -X "$1" -H "X-API-Key: $key" -H 'Content-Type: application/json' ${3:+--data-binary "$3"} "$url$2"
}

failed=0
same() { # WHAT GOT WANT
	if [ "$2" = "$3" ]; then echo "ok    $1: ${2:-nothing}"; else
		echo "FAIL  $1: \"$2\", want \"$3\"" >&2
		failed=1
	fi
}
deploy() { # APP SECURITY(JSON) COMPOSE, or an image's VOLUMES(JSON) when that's a list
	local id out status
	out="$(api POST /deployments "$(jq -n --arg app "$1" --argjson s "$2" --arg c "$3" --arg i "$busybox" \
		'{app: $app, environment: "prod", node: "local", security: $s} + (if $c | startswith("[") then {image: $i, command: ["sleep", "9999"], volumes: ($c | fromjson)} else {compose: $c} end)')")"
	id="$(jq -r '.id // empty' <<<"$out")"
	[ -n "$id" ] || { echo "refused: $out"; return; }
	for _ in $(seq 180); do
		out="$(api GET "/deployments/$id")"
		status="$(jq -r .status <<<"$out")"
		case "$status" in succeeded) return ;; failed) break ;; esac
		sleep 0.5
	done
	jq -r '"\(.status): \(.message)"' <<<"$out"
}
look() { api GET /nodes/local/container-checks >"$tmp/r"; }
about() { # NAME: its status and what's said of it
	jq -r --arg n "$1" '.containers[] | select(.name == $n) | "\(.status)\(if .accepted then " accepted" else "" end): \(if .status == "looser" then .more else .reaches end | join("; "))"' "$tmp/r"
}
alerts() { api GET /alerts | jq -r '[.[] | select(.kind == "container-looser") | "\(.severity) \(.subject)"] | sort | join(", ")'; }

# Every way a stack can be given more, on purpose
read -r -d '' wide <<'YAML' || true
services:
  plain: {image: "busybox:1.37", command: sleep 9999, init: true, volumes: ["data:/data", "/srv/ro:/ro:ro"], configs: [c], secrets: [s]}
  power: {image: "busybox:1.37", command: sleep 9999, init: true, privileged: true, pid: host}
  net:
    image: busybox:1.37
    command: sleep 9999
    init: true
    network_mode: host
    cap_add: [SYS_PTRACE]
    cap_drop: [CHOWN]
    security_opt: ["seccomp:unconfined", "apparmor=unconfined"]
    devices: ["/dev/null:/dev/x"]
    device_cgroup_rules: ["c 1:3 r"]
    volumes: ["/var/run/docker.sock:/var/run/docker.sock", "etc:/node"]
  beside: {image: "busybox:1.37", command: sleep 9999, init: true, network_mode: "service:plain", volumes_from: [plain], sysctls: {kernel.msgmax: 65536}, user: "5"}
volumes:
  data: {}
  etc: {driver: local, driver_opts: {type: none, o: bind, device: /etc}}
configs: {c: {file: /etc/hostname}}
secrets: {s: {file: /etc/hosts}}
YAML
on sh -c "mkdir -p /srv/ro; touch /etc/localtime"
# Side by side: each waits for its containers to stay up
deploy wide '"default"' "$wide" >"$tmp/wide" &
deploy narrow '{"profile": "strict", "user": "7"}' 'services: {web: {image: "busybox:1.37", command: sleep 9999, init: true}}' >"$tmp/narrow" &
deploy single '{"profile": "strict", "user": "7", "cap_add": []}' '["data:/data", "/srv/ro:/ro:ro"]' >"$tmp/single" &
half='services: {web: {image: "busybox:1.37", command: sleep 9999, init: true}}'
deploy half '"default"' "$half" >"$tmp/half" &
deploy old '"docker"' '["/srv/ro:/rw"]' >"$tmp/old" &
wait
for a in wide narrow single old half; do same "$a is deployed" "$(cat "$tmp/$a")" ""; done
look
same "all as deployed" "$(jq -c '[.error, .containers]' "$tmp/r")" "[null,[]]"
same "and counted" "$(jq .running "$tmp/r")" "$(on docker ps -q | wc -l)"
same "no alerts" "$(alerts)" ""

# By hand
name() { on docker ps --filter "label=docktrine.app=$1" ${2:+--filter "label=com.docker.compose.service=$2"} --format '{{.Names}}'; }
again() { # NAME ARGS...: the same container, made again with these instead
	local labels
	labels="$(on docker inspect "$1" | jq -r '.[0].Config.Labels | to_entries[] | select(.key | test("^(docktrine|com.docker)")) | "--label=\(.key)=\(.value)"')"
	on docker rm -f "$1" >/dev/null
	# shellcheck disable=SC2086
	on docker run -d --init --name "$1" $labels "${@:2}" "$busybox" sleep 9999 >/dev/null
}
on docker update --pids-limit -1 "$(name single)" >/dev/null
single="$(name single)" narrow="$(name narrow web)" plain="$(name wide plain)"
strict=(--user 7 --cap-drop ALL --read-only --security-opt no-new-privileges --pids-limit 1024)
look
same "docker update" "$(about "$single")" "looser: has no limit on processes"
same "its alert" "$(alerts)" "warning local single/prod"
again "$single" "${strict[@]}" --tmpfs /tmp -v single-prod-data:/data -v /srv/ro:/ro
again "$narrow" "${strict[@]:2}" --privileged -v /:/host:ro
look
same "a path it could only read" "$(about "$single")" "looser: can write to the node's /srv/ro, which it was given to read"
same "privileged" "$(about "$narrow")" "looser: is privileged; mounts the node's /, with its Docker socket in it; runs as root"
same "critical now" "$(alerts)" "critical local narrow/prod, critical local single/prod"

# A service from an `include:` has compose's labels only
on docker rm -f "$(name half web)" >/dev/null
included() { # ARGS...
	on docker rm -f included >/dev/null 2>&1 || true
	on docker run -d --name included --label com.docker.compose.project=half-prod --label com.docker.compose.service=web "$@" "$busybox" sleep 9999 >/dev/null
}
asDefault=(--cap-drop NET_RAW --security-opt no-new-privileges --pids-limit 2048)
included "${asDefault[@]}"
look
same "by its project" "$(about included)" ""
included "${asDefault[@]:2}"
look
same "by its project, with more" "$(about included)" "looser: has the capability NET_RAW"
on docker rm -f included >/dev/null

# Not Docktrine's
on docker run -d --name harmless -v x:/x -v /etc/localtime:/etc/localtime:ro "$busybox" sleep 9999 >/dev/null
on docker run -d --name agent -v /var/run/docker.sock:/var/run/docker.sock "$busybox" sleep 9999 >/dev/null
on docker volume create --opt type=none --opt o=bind --opt device=/etc sneaky >/dev/null
on docker run -d --name volume -v sneaky:/x "$busybox" sleep 9999 >/dev/null
on docker run -d --name claims-app --label docktrine.app=old --label docktrine.env=prod --label docktrine.deployment=999 --pid host "$busybox" sleep 9999 >/dev/null
on docker run -d --name claims-service --label docktrine.app=wide --label docktrine.env=prod --label com.docker.compose.service=nope \
	--label "docktrine.deployment=$(on docker inspect "$plain" | jq -r '.[0].Config.Labels["docktrine.deployment"]')" --privileged "$busybox" sleep 9999 >/dev/null
on docker run -d --name claims-own --label docktrine.role=lb --network host --cap-add SYS_ADMIN "$busybox" sleep 9999 >/dev/null
on docker run -d --name claims-socket --label docktrine.role=socket -v /var/run/docker.sock:/s "$busybox" sleep 9999 >/dev/null
look
same "one that doesn't reach it" "$(about harmless)" ""
same "the socket" "$(about agent)" "foreign: has the node's Docker socket (/var/run/docker.sock)"
same "through a volume" "$(about volume)" "foreign: mounts the node's /etc through the volume sneaky"
same "no such deployment" "$(about claims-app)" "foreign: sees the node's processes"
same "no such service" "$(about claims-service)" "foreign: is privileged"
same "not like Docktrine's own" "$(about claims-own)" "foreign: has the capability SYS_ADMIN; is on the node's own network"
same "a name that's not its own" "$(about claims-socket)" "foreign: has the node's Docker socket (/var/run/docker.sock)"

# Accepting, through the CLI
bin="$(on docker exec docktrine sh -c 'ls /app/cli/docktrine-linux-'"$(docker version -f '{{.Server.Arch}}')")"
cli() { on docker exec -e DOCKTRINE_API_URL=http://127.0.0.1:3000 -e DOCKTRINE_API_KEY="$key" docktrine "$bin" "$@"; }
cli nodes accept local agent --reason "We manage the node with it"
look
same "accepted" "$(about agent)" "foreign accepted: has the node's Docker socket (/var/run/docker.sock)"
cli nodes containers local
on docker rm -f agent >/dev/null
on docker run -d --name agent --pid host -v /var/run/docker.sock:/var/run/docker.sock "$busybox" sleep 9999 >/dev/null
look
same "not with a new way to the node" "$(about agent)" "foreign: has the node's Docker socket (/var/run/docker.sock); sees the node's processes"
same "a looser one can't be" "$(api POST /nodes/local/container-checks/accept "{\"container\":\"$narrow\",\"reason\":\"x\"}" | jq -r '.error | test("deploy that again")')" true
cli nodes accept local agent --revoke

# Deployed again
deploy narrow '{"profile": "strict", "user": "7"}' 'services: {web: {image: "busybox:1.37", command: sleep 9999, init: true}}' >"$tmp/narrow" &
deploy single '{"profile": "strict", "user": "7"}' '["data:/data", "/srv/ro:/ro:ro"]' >"$tmp/single" &
# One that fails leaves what it had started, with what it gave
deploy half '"docker"' 'services: {web: {image: "busybox:1.37", command: sleep 9999, init: true, cap_add: [SYS_PTRACE]}, bad: {image: "busybox:1.37", command: "false"}}' >"$tmp/half" &
wait
look
same "one fails" "$(cut -d: -f1 "$tmp/half") $(on docker inspect "$(name half web)" | jq -c '.[0].HostConfig.CapAdd')" 'failed ["CAP_SYS_PTRACE"]'
same "deployed again" "$(cat "$tmp/narrow" "$tmp/single")$(jq -r '[.containers[] | select(.status != "foreign") | .name] | join(" ")' "$tmp/r")$(alerts)" ""

[ "$failed" = 0 ] && echo "All good"
exit "$failed"
