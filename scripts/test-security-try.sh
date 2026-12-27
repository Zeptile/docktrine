#!/usr/bin/env bash
# Tests a node's minimum security profile and `security try`: tries profiles
# on real containers through Docktrine's API, reads the limits from inside
# them, and checks that what doesn't work goes back.
#
#   scripts/test-security-try.sh            # builds docktrine:security-try-test first
#   scripts/test-security-try.sh IMAGE      # tests an image that already exists
#
# Docktrine and the apps run on a throwaway node, Docker in a container
# (docker:dind) that this script starts and removes. It touches nothing else
# on this machine. NODE is the container's name. The cases run side by side:
# a watch lasts a minute at least.
set -euo pipefail
cd "$(dirname "$0")/.."

node="${NODE:-docktrine-security-try-test}"
image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine:security-try-test
	docker build -q -t "$image" .
fi
busybox=busybox:1.37

tmp="$(mktemp -d)"
trap 'docker rm -fv "$node" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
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

# The answer, then its status on a line of its own. Docktrine may restart
# meanwhile: reading is tried again, and it waits for what changes something
api() { # METHOD PATH [BODY]
	local again=(--retry 20 --retry-delay 1 --retry-connrefused)
	[ "$1" != GET ] || again+=(--retry-all-errors)
	(
		[ "$1" = GET ] || flock -s 9
		request "$@"
	) 9>>"$tmp/restart"
}
request() {
	curl -sS "${again[@]}" -w '\n%{http_code}' -X "$1" -H "X-API-Key: $key" -H 'Content-Type: application/json' ${3:+--data-binary "$3"} "$url$2"
}
get() { api GET "$1" | head -n -1; }
ok() { echo "ok    $1"; }
bad() { echo "FAIL  $1" >&2; touch "$tmp/failed"; }
expect() { # WHAT OUTPUT PATTERN
	if grep -q -- "$3" <<<"$2"; then ok "$1"; else bad "$1: no \"$3\" in: $2"; fi
}
same() { # WHAT GOT WANT
	if [ "$2" = "$3" ]; then ok "$1: $2"; else bad "$1: $2, want $3"; fi
}
ended() { # ID: how a deployment ended, and its log
	local out=
	for _ in $(seq 240); do
		out="$(get "/deployments/$1")"
		case "$(jq -r .status <<<"$out")" in succeeded | failed) break ;; esac
		sleep 0.5
	done
	jq -r '.status, .message, .log' <<<"$out"
}
# A deploy that a restart interrupts has failed, so the restart waits for it
deploy() { (flock -s 9; ended "$(api POST /deployments "$1" | head -n -1 | jq -r .id)") 9>>"$tmp/restart"; } # SPEC
try() { api POST "/apps/$1/prod/security/try" "$2"; }                         # APP BODY
trial() { # APP: how its trial ended
	local out=
	for _ in $(seq 400); do
		out="$(get "/apps/$1/prod/security")"
		case "$(jq -r .trial.state <<<"$out")" in deploying | watching | going_back) sleep 0.5 ;; *) break ;; esac
	done
	jq -c .trial <<<"$out"
	# Why it couldn't go back is in that deployment's log
	[ "$(jq -r .trial.state <<<"$out")" != failed ] ||
		get "/deployments/$(jq .trial.back_deployment_id <<<"$out")" | jq -r .log >&2
}
watching() { # APP
	for _ in $(seq 200); do
		[ "$(get "/apps/$1/prod/security" | jq -r .trial.state)" = deploying ] || return 0
		sleep 0.5
	done
}
id() { on docker ps -aq --no-trunc --filter "label=docktrine.app=$1" ${2:+--filter "label=com.docker.compose.service=$2"}; }
# Capabilities it could have, new privileges, user, and a write
inside() {
	on docker exec "$1" sh -c 'grep -E "CapBnd|NoNewPrivs" /proc/self/status | cut -f2 | tr "\n" " "; id -u | tr "\n" " "
		touch /x 2>/dev/null && echo writes || echo read-only'
}
spec() { # APP COMMAND [MORE]
	jq -n --arg app "$1" --arg i "$busybox" --arg w "$2" --argjson m "${3:-{\}}" \
		'{app: $app, environment: "prod", node: "local", image: $i, command: ["sh", "-c", $w]} + $m'
}
most=00000000a80405fb none=0000000000000000
sleeps='trap exit TERM; while :; do sleep 1; done'

# It works: the profile is kept, and outlives a deploy that names none
works() {
	expect "works: deployed" "$(deploy "$(spec works "$sleeps")")" ^succeeded
	local out before; before="$(id works)"
	out="$(try works '{"security": {"profile": "strict", "user": "1000"}, "dry_run": true}')"
	expect "works: a dry run says what it would do" "$out" '"to":{"profile":"strict","user":"1000"}'
	same "works: and does nothing" "$(id works)" "$before"
	out="$(try works '{"security": {"profile": "strict", "user": "1000"}, "minutes": 1}')"
	expect "works: tried" "$out" '"state":"deploying"'
	expect "works: once at a time" "$(try works '{"security": {"profile": "strict", "user": "7"}}')" "is being tried on works/prod already"
	watching works
	same "works: the environment's stays meanwhile" "$(get /apps/works/prod/security | jq -r .security.profile)" default
	expect "works: kept" "$(trial works)" '"state":"kept"'
	same "works: inside" "$(inside "$(id works)")" "$none 1 1000 read-only"
	expect "works: deployed without security:" "$(deploy "$(spec works "$sleeps")")" "Security profile: strict, as user 1000"
}

# It can't write and goes on: kept, but said
quiet() {
	expect "quiet: deployed" "$(deploy "$(spec quiet 'trap exit TERM; while :; do echo 1 > /state; sleep 1; done')")" ^succeeded
	try quiet '{"security": {"profile": "strict", "user": "root"}, "minutes": 1}' >/dev/null
	local out; out="$(trial quiet)"
	expect "quiet: kept" "$out" '"state":"kept".*its log says that something'
	expect "quiet: says what" "$out" '"add":"writable: \[/state\]"'
}

# It fails once it's being watched
late() {
	expect "late: deployed" "$(deploy "$(spec late 'sleep 14; mkdir -p /var/run/app; echo 1 > /var/run/app/pid || exit 3; while :; do sleep 1; done')")" ^succeeded
	local out; out="$(try late '{"security": {"profile": "strict", "user": "root"}, "minutes": 1}')"
	out="$(trial late)"
	expect "late: put back" "$out" '"state":"put_back".*restarted'
	expect "late: says why" "$out" '"add":"writable: \[/var/run'
	same "late: inside" "$(inside "$(id late)")" "$most 1 0 writes"
	same "late: one container" "$(id late | wc -l)" 1
	same "late: the profile stays" "$(get /apps/late/prod/security | jq -r '.security.profile, .running.profile' | xargs)" "default default"
	same "late: a rollback won't pick it" "$(get "/deployments/$(jq .deployment_id <<<"$out")" | jq -r .status)" failed
}

# It fails while it's deployed: what ran was never stopped
early() {
	expect "early: deployed" "$(deploy "$(spec early 'echo 1 > /state || exit 3; while :; do sleep 1; done')")" ^succeeded
	local before out; before="$(id early)"
	try early '{"security": {"profile": "strict", "user": "root"}}' >/dev/null
	out="$(trial early)"
	expect "early: put back" "$out" '"state":"put_back".*What ran before still runs'
	expect "early: says why" "$out" '"add":"writable: \[/state\]"'
	same "early: the same container" "$(id early)" "$before"
}

# What the check before it finds
volume() {
	expect "volume: deployed" "$(deploy "$(spec volume "echo 1 > /data/db; $sleeps" '{"volumes": ["data:/data"]}')")" ^succeeded
	expect "volume: root has to be named" "$(try volume '{"security": "strict"}')" 'runs as root'
	local out before; before="$(id volume)"
	out="$(try volume '{"security": {"profile": "strict", "user": "1000"}}')"
	expect "volume: refused" "$out" "user 1000 can't write to 2 of the 2 files looked at, such as /data, which is 0:0's"
	same "volume: with 409" "$(tail -n 1 <<<"$out")" 409
	same "volume: and untouched" "$(id volume)" "$before"
	on docker run --rm -v volume-prod-data:/d $busybox chown -R 1000 /d
	same "volume: fine once it's theirs" "$(try volume '{"security": {"profile": "strict", "user": "1000"}, "dry_run": true}' | head -n -1 | jq -c .plan.volumes)" "[]"
}

# A stack goes back whole, and says which service it was
stack() {
	local file out
	file="services:
  web: {image: $busybox, user: '1000', init: true, command: sleep 1000000}
  worker: {image: $busybox, user: '0', restart: always, command: [sh, -c, 'touch /home/queue/x || touch /home/queue || exit 4; while :; do sleep 1; done']}"
	expect "stack: deployed" "$(deploy "$(jq -n --arg c "$file" '{app: "stack", environment: "prod", node: "local", compose: $c}')")" ^succeeded
	try stack '{"security": "strict"}' >/dev/null
	out="$(trial stack)"
	expect "stack: put back" "$out" '"state":"put_back"'
	expect "stack: says why" "$out" '"service":"worker","text":"it writes to /home'
	same "stack: web inside" "$(inside "$(id stack web)")" "$most 1 1000 read-only"
	same "stack: worker inside" "$(inside "$(id stack worker)")" "$most 1 0 writes"
	try stack '{"security": {"profile": "strict", "services": {"worker": "default"}}, "minutes": 1}' >/dev/null
	expect "stack: kept with an exception" "$(trial stack)" '"state":"kept"'
	same "stack: web inside" "$(inside "$(id stack web)")" "$none 1 1000 read-only"
	same "stack: worker inside" "$(inside "$(id stack worker)")" "$most 1 0 writes"
}

# Another deploy comes in between
overtaken() {
	expect "overtaken: deployed" "$(deploy "$(spec overtaken "$sleeps")")" ^succeeded
	try overtaken '{"security": {"profile": "strict", "user": "1000"}, "minutes": 5}' >/dev/null
	watching overtaken
	expect "overtaken: by a deploy" "$(deploy "$(spec overtaken "$sleeps")")" "Security profile: default"
	expect "overtaken: not known" "$(trial overtaken)" '"state":"unsure"'
	same "overtaken: inside" "$(inside "$(id overtaken)")" "$most 1 0 writes"
}

# The node's minimum, for someone without host access
minimum() {
	local invite out raw jar="$tmp/jar"
	invite="$(api POST /users '{"username": "dee", "grants": [{"role": "deployer", "scope": "*"}]}')"
	curl -sS -c "$jar" -H 'Content-Type: application/json' -d '{"password": "correct horse battery"}' \
		"$url/auth/invite/$(grep -oE '"(token|invite_token)":"[^"]+' <<<"$invite" | head -n 1 | cut -d'"' -f4)" >/dev/null
	as() { curl -sS -b "$jar" -H 'Content-Type: application/json' -H "Origin: ${url%/api}" -H 'X-Docktrine-Client: test' -d "$1" "$url/deployments"; }
	expect "minimum: below it needs host access" "$(as "$(spec below "$sleeps" '{"security": "docker"}')")" "below local's minimum, the default profile"
	raw="$(jq -n --arg c "services: {web: {image: $busybox, init: true, command: sleep 1000000, cap_add: [NET_RAW]}}" '{app: "raw", environment: "prod", node: "local", compose: $c}')"
	out="$(ended "$(as "$raw" | jq -r .id)")"
	expect "minimum: what the file adds counts" "$out" "runs web with NET_RAW, below local's minimum"
	same "minimum: and nothing ran" "$(id raw)" ""
	out="$(deploy "$raw")"
	expect "minimum: an admin may" "$out" "^succeeded"
	expect "minimum: and the log says so" "$out" "Note: it runs web with NET_RAW, below local's minimum"
	expect "minimum: and the audit log" "$(get '/audit?limit=200')" '"env.below_minimum"'
	expect "minimum: listed" "$(get /nodes/local/minimum)" '"app":"raw"'
}

cases=(works quiet late early volume stack overtaken minimum)
[ $# -lt 2 ] || cases=("${@:2}")
for c in "${cases[@]}"; do { "$c"; touch "$tmp/done-$c"; } & done
# Docktrine restarts while some are being watched
sleep 40
(flock 9; on docker restart docktrine >/dev/null; up) 9>>"$tmp/restart"
wait
for c in "${cases[@]}"; do [ -e "$tmp/done-$c" ] || bad "$c: stopped halfway"; done
[ ! -e "$tmp/failed" ] || { on docker logs --tail 60 docktrine >&2; exit 1; }
echo "All fine"
