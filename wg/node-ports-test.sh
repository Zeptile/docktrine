#!/usr/bin/env bash
# Tests the report on who connects to a node's own ports, on a throwaway
# node: Docker in a container (docker:dind) that this script starts and
# removes. It touches nothing else on this machine.
#
#   wg/node-ports-test.sh            # builds docktrine-wg:node-ports-test first
#   wg/node-ports-test.sh IMAGE      # tests an image that already exists
#
# TestNodePorts (internal/deploy) has containers open the node's ports over
# IPv4 and IPv6, tcp and udp, by every address it has, and through ports
# that containers publish. The report must have those the node answered, and
# not the refused ones, those its firewall drops, or those Docker forwards.
#
# NODE is the container's name (docktrine-node-ports-test).
set -euo pipefail
cd "$(dirname "$0")/.."

node="${NODE:-docktrine-node-ports-test}"
image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine-wg:node-ports-test
	docker build -q -f wg/Dockerfile -t "$image" .
fi
busybox=busybox:1.37

trap 'docker rm -fv "$node" >/dev/null 2>&1 || true' EXIT
# Without TLS, on this machine's loopback only
docker run -d --privileged --name "$node" -e DOCKER_TLS_CERTDIR= \
	-p 127.0.0.1::2375 docker:dind >/dev/null
for i in $(seq 60); do
	docker exec "$node" docker version >/dev/null 2>&1 && break
	if [ "$i" = 60 ]; then
		echo "the node's Docker didn't start" >&2
		docker logs --tail 20 "$node" >&2
		exit 1
	fi
	sleep 1
done
docker image inspect "$busybox" >/dev/null 2>&1 || docker pull -q "$busybox"
for i in "$image" "$busybox"; do
	docker save "$i" | docker exec -i "$node" docker load -q
done

DOCKTRINE_NODEPORTS_TEST_HOST="tcp://$(docker port "$node" 2375/tcp)" \
	DOCKTRINE_NODEPORTS_TEST_IMAGE="$image" \
	go test ./internal/deploy -run '^TestNodePorts$' -count=1 -v
