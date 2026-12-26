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
# TestAgentLimits (internal/wgnet/hub) has Docktrine start its agent there and
# tear it down, and reads from inside what each of its containers may do.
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

# The host keys that Docktrine reads on a node
docker exec "$node" sh -c 'mkdir -p /etc/ssh && echo "ssh-ed25519 AAAA node" >/etc/ssh/ssh_host_ed25519_key.pub'

export DOCKTRINE_NODEPORTS_TEST_IMAGE="$image"
DOCKTRINE_NODEPORTS_TEST_HOST="tcp://$(docker port "$node" 2375/tcp)"
export DOCKTRINE_NODEPORTS_TEST_HOST
# Docker in this node gives containers no AppArmor profile, so on an Ubuntu
# host the one it has for /usr/bin/wg applies, which only reads
# /etc/wireguard. On a real node Docker's own is there instead. Elsewhere in
# the PATH, wg has none
docker exec -i "$node" docker build -q -t docktrine-wg:limits - <<EOF
FROM $image
RUN mv /usr/bin/wg /usr/local/bin/wg
EOF
DOCKTRINE_NODEPORTS_TEST_IMAGE=docktrine-wg:limits \
	go test ./internal/wgnet/hub -run '^TestAgentLimits$' -count=1 -v
go test ./internal/deploy -run '^TestNodePorts$' -count=1 -v
