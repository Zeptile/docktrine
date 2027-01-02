#!/usr/bin/env bash
# Two throwaway nodes keep each other's backups, one dies, and its app is
# restored on the other: TestRestoreElsewhere in internal/deploy. Each part has
# nodes of its own, which are Docker in Docker on a network of their own, and
# they run side by side. All of it is removed at the end.
#
#   restore.sh                 # all
#   restore.sh gone            # one of: cut gone back unmounted
#
#   AGENT=image    # of wg/Dockerfile; built when it isn't given
#   PREFIX=name    # of the containers and networks
set -euo pipefail
here="$(cd "$(dirname "$0")/../.." && pwd)"
prefix="${PREFIX:-docktrine-restore}"
agent="${AGENT:-}"
# Given to the nodes, so that they don't each download it
helper="$(sed -n 's/^const helperImage = "\(.*\)"$/\1/p' "$here/internal/deploy/stack.go")"
parts=("$@")
[ $# -gt 0 ] || parts=(cut gone back unmounted)
work="$(mktemp -d)"
clean() {
	for p in "${parts[@]}"; do
		docker rm -fv "$prefix-$p-n1" "$prefix-$p-n2" >/dev/null 2>&1 || true
		docker network rm "$prefix-$p" >/dev/null 2>&1 || true
	done
	rm -rf "$work"
}
trap clean EXIT
if [ -z "$agent" ]; then
	agent=docktrine-wg:restore-test
	docker build -q -f "$here/wg/Dockerfile" -t "$agent" "$here" >/dev/null &
fi
docker image inspect "$helper" >/dev/null 2>&1 || docker pull -q "$helper" >/dev/null
(cd "$here/internal/deploy" && go test -c -o "$work/deploy.test" .)
wait

node() {
	# Docker listens without TLS, on this network only. Docker in Docker
	# breaks the DNS server that such a network has
	docker run -d --privileged --name "$1-$2" --network "$1" --dns 1.1.1.1 -e DOCKER_TLS_CERTDIR= docker:dind \
		--host=tcp://0.0.0.0:2375 --host=unix:///var/run/docker.sock --tls=false >/dev/null
	for _ in $(seq 120); do docker exec "$1-$2" docker info >/dev/null 2>&1 && break; sleep 0.5; done
	docker save "$agent" "$helper" | docker exec -i "$1-$2" docker load >/dev/null
	docker exec "$1-$2" docker tag "${helper#*@}" "${helper%@*}"
}
ip() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$1"; }
part() {
	local bed="$prefix-$1" first
	docker network create "$bed" >/dev/null
	node "$bed" n1 & first=$!
	node "$bed" n2
	wait "$first"
	cd "$work"
	env -u DOCKTRINE_API_URL -u DOCKTRINE_API_KEY DOCKTRINE_RESTORE_TEST="$bed" PART="$1" AGENT="$agent" N1="$(ip "$bed-n1")" N2="$(ip "$bed-n2")" \
		./deploy.test -test.v -test.timeout "${TIMEOUT:-5m}" -test.run '^TestRestoreElsewhere$'
}
declare -A running
for p in "${parts[@]}"; do
	part "$p" >"$work/$p.log" 2>&1 & running[$p]=$!
done
failed=0
for p in "${parts[@]}"; do
	if wait "${running[$p]}" && grep -q -- "--- PASS: TestRestoreElsewhere " "$work/$p.log"; then
		echo "== $p: $(grep -- '--- PASS' "$work/$p.log")"
		grep "restore_test.go" "$work/$p.log" || true
	else
		failed=1
		echo "== $p FAILED"
		sed "/^panic: test timed out/,\$d" "$work/$p.log" | tail -60
	fi
done
exit $failed
