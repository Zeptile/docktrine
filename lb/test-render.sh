#!/usr/bin/env bash
# Loads configs rendered by internal/lb into a real docktrine-lb container,
# through the admin client, and sends requests through them
# (TestAgainstCaddy, TestAgainstCaddyL4 for tcp and udp routes, whose
# echo servers run in the test's own container, "tester", and
# TestAgainstCaddyFailover and TestAgainstCaddyBackups, which kill and
# restart backends through Docker's socket, TestAgainstCaddyFirewall, and
# TestAgainstCaddyRateLimits and TestAgainstCaddyBans). Needs Docker and Go;
# touches nothing but the containers, volume and network it creates (all
# named lb-render-*).
#
#   lb/test-render.sh                 # builds docktrine-lb:render first
#   lb/test-render.sh IMAGE           # tests an image that already exists
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(dirname "$here")"
image="${1:-}"
whoami=traefik/whoami:v1.10.3
busybox=busybox:1.37

p=lb-render
net=$p-net
sock_vol=$p-sock
# Under /dist (ignored by git), where the Docker daemon can see it
bin="$root/dist/lb-render-test"

cleanup() {
	docker rm -f $p-lb $p-app $p-nas $p-docktrine $p-app1 $p-app2 $p-app3 >/dev/null 2>&1 || true
	docker volume rm $sock_vol >/dev/null 2>&1 || true
	docker network rm $net >/dev/null 2>&1 || true
	rm -rf "$bin"
}
trap cleanup EXIT

if [ -z "$image" ]; then
	image=docktrine-lb:render
	docker build -q -t "$image" "$here" >/dev/null
fi
echo "image: $image"

cleanup
# A static test binary, run as root next to the docktrine-lb container like
# the docktrine container: the admin socket is 0600
mkdir -p "$bin"
(cd "$root" && CGO_ENABLED=0 go test -c -o "$bin/lb.test" ./internal/lb)

docker network create $net >/dev/null
docker volume create $sock_vol >/dev/null
for name in app nas docktrine app1 app2 app3; do
	docker run -d --name $p-$name --network $net --network-alias $name "$whoami" --name $name >/dev/null
done
docker run -d --name $p-lb --network $net --network-alias lb -v $sock_vol:/run/docktrine-lb "$image" >/dev/null

for _ in $(seq 1 50); do
	docker exec $p-lb test -S /run/docktrine-lb/admin.sock && break
	sleep 0.2
done

docker run --rm --network $net --network-alias tester --user 0 \
	-v $sock_vol:/run/docktrine-lb -v /var/run/docker.sock:/var/run/docker.sock \
	-v "$bin":/bin-test:ro -v "$root/internal/lb":/src:ro -w /src \
	-e DOCKTRINE_LB_TEST_SOCKET=/run/docktrine-lb/admin.sock -e DOCKTRINE_LB_TEST_HOST=lb \
	-e DOCKTRINE_LB_TEST_DOCKER=/var/run/docker.sock -e DOCKTRINE_LB_TEST_PREFIX=$p- \
	"$busybox" /bin-test/lb.test -test.run TestAgainstCaddy -test.v ||
	{ docker logs --tail 40 $p-lb >&2; exit 1; }
