#!/usr/bin/env bash
# Runs the load balancer's instance manager (internal/lb/gateway) against
# the real docktrine-lb image on this machine's Docker, with Pebble as the
# ACME CA (TestAgainstDocker): deploy, certificates, restarts, upgrade,
# refused configs, revert, safe mode. Then the migration from NPM
# (TestSideBySideAgainstDocker), with two whoami containers as NPM. Then
# certificates and alerts (TestCertificatesAgainstDocker). Needs Docker and Go; touches nothing
# but the containers, volumes and network it creates (all named lb-gw-*)
# and the docktrine-lb:gw-* tags.
#
#   lb/test-gateway.sh                # builds docktrine-lb:gw-a first
#   lb/test-gateway.sh IMAGE          # tests an image that already exists
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(dirname "$here")"
image="${1:-}"
pebble=ghcr.io/letsencrypt/pebble:2.8.0
whoami=traefik/whoami:v1.10.3
busybox=busybox:1.37

p=lb-gw
net=$p-net
# Under /dist (ignored by git), where the Docker daemon can see it
bin="$root/dist/lb-gateway-test"

cleanup() {
	docker rm -f $p-lb $p-app $p-pebble $p-npm $p-npm-http >/dev/null 2>&1 || true
	docker volume rm $p-data $p-admin >/dev/null 2>&1 || true
	docker network rm $net >/dev/null 2>&1 || true
	docker rmi docktrine-lb:gw-b >/dev/null 2>&1 || true
	rm -rf "$bin"
}
trap cleanup EXIT

if [ -z "$image" ]; then
	image=docktrine-lb:gw-a
	docker build -q -t "$image" "$here" >/dev/null
fi
# The "new version" for the upgrade: the same image under another tag
image2=docktrine-lb:gw-b
echo "image: $image, upgrade to $image2"

cleanup
docker tag "$image" "$image2"
mkdir -p "$bin"
# The test needs cgo for SQLite; linked statically to run in busybox
# (the linker's warnings about dlopen and getaddrinfo don't apply)
(cd "$root" && CGO_ENABLED=1 go test -c -tags netgo,osusergo \
	-ldflags '-linkmode external -extldflags -static' -o "$bin/gateway.test" ./internal/lb/gateway) \
	>"$bin/build.log" 2>&1 || { cat "$bin/build.log" >&2; exit 1; }

docker network create $net >/dev/null
docker run -d --name $p-pebble --network $net --network-alias pebble \
	-e PEBBLE_VA_ALWAYS_VALID=1 -e PEBBLE_VA_NOSLEEP=1 "$pebble" >/dev/null
docker run -d --name $p-app --network $net --network-alias app "$whoami" --name app >/dev/null
# NPM moved behind the load balancer: TLS on 8443 with a certificate of its
# own, plain HTTP on 8080
docker run -d --name $p-npm --network $net --network-alias npm \
	-v "$root/internal/lb/testdata":/certs:ro "$whoami" \
	--name npm --port 8443 --cert /certs/nas-cert.pem --key /certs/nas-key.pem >/dev/null
docker run -d --name $p-npm-http --network $net --network-alias npm-http "$whoami" --name npm-http --port 8080 >/dev/null
# Caddy trusts Pebble's HTTPS through a PEM file in its data volume
docker volume create $p-data >/dev/null
docker run --rm -v $p-data:/data -v "$bin":/bin-test "$busybox" true
docker cp $p-pebble:/test/certs/pebble.minica.pem "$bin/pebble.minica.pem"
docker run --rm -v $p-data:/data -v "$bin":/bin-test:ro "$busybox" cp /bin-test/pebble.minica.pem /data/

docker run --rm --network $net --user 0 \
	-v /var/run/docker.sock:/var/run/docker.sock \
	-v $p-admin:/run/docktrine-lb \
	-v "$bin":/bin-test:ro \
	-e DOCKTRINE_LB_TEST_IMAGE="$image" -e DOCKTRINE_LB_TEST_IMAGE2="$image2" \
	-e DOCKTRINE_LB_TEST_NETWORK=$net -e DOCKTRINE_LB_TEST_PREFIX=$p \
	"$busybox" /bin-test/gateway.test -test.run 'TestAgainstDocker|TestSideBySideAgainstDocker|TestCertificatesAgainstDocker' -test.v ||
	{ docker logs --tail 40 $p-lb >&2; exit 1; }
