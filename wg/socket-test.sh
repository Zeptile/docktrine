#!/usr/bin/env bash
# Tests the filter between a node's ingress and Docker's socket with a real
# Traefik, on a throwaway node: Docker in a container (docker:dind) that this
# script starts and removes. It touches nothing else on this machine.
#
#   wg/socket-test.sh                # builds docktrine-wg:socket-test first
#   wg/socket-test.sh IMAGE          # tests an image that already exists
#
# TestIngressSocket (internal/deploy) switches an ingress that has Docker's
# own socket to the filter, then has apps come, go and be replaced, restarts
# and stops the filter, and tries what it must refuse. Then the node reboots,
# and its routes must come back by themselves.
#
# NODE is the container's name (docktrine-socket-test).
set -euo pipefail
cd "$(dirname "$0")/.."

node="${NODE:-docktrine-socket-test}"
image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine-wg:socket-test
	docker build -q -f wg/Dockerfile -t "$image" .
fi
traefik=traefik:v3.6 whoami=traefik/whoami:v1.10.3

trap 'docker rm -fv "$node" >/dev/null 2>&1 || true' EXIT
# Without TLS, on this machine's loopback only
docker run -d --privileged --name "$node" -e DOCKER_TLS_CERTDIR= \
	-p 127.0.0.1::2375 -p 127.0.0.1::8880 docker:dind >/dev/null
wait_docker() {
	for _ in $(seq 60); do
		docker exec "$node" docker version >/dev/null 2>&1 && return
		sleep 1
	done
	echo "the node's Docker didn't start" >&2
	docker logs --tail 20 "$node" >&2
	exit 1
}
wait_docker
for i in "$traefik" "$whoami"; do
	docker image inspect "$i" >/dev/null 2>&1 || docker pull -q "$i"
done
for i in "$image" "$traefik" "$whoami"; do
	docker save "$i" | docker exec -i "$node" docker load -q
done

DOCKTRINE_INGRESS_TEST_HOST="tcp://$(docker port "$node" 2375/tcp)" \
	DOCKTRINE_INGRESS_TEST_URL="http://$(docker port "$node" 8880/tcp)" \
	DOCKTRINE_INGRESS_TEST_IMAGE="$image" \
	go test ./internal/deploy -run '^TestIngressSocket$' -count=1 -v

echo "Rebooting the node"
docker restart "$node" >/dev/null
wait_docker
url="http://$(docker port "$node" 8880/tcp)"
for i in $(seq 60); do
	if curl -fsS -m 3 -H 'Host: one.test' "$url" 2>/dev/null | grep -q '^Name: one-b'; then
		echo "one-b answers $i s after the node's Docker"
		echo "PASS"
		exit 0
	fi
	sleep 1
done
echo "FAIL: no route after a reboot" >&2
docker exec "$node" docker ps -a >&2
docker exec "$node" docker logs --tail 20 docktrine-ingress >&2
exit 1
