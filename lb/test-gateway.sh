#!/usr/bin/env bash
# Runs the load balancer's instance manager (internal/lb/gateway) against
# the real docktrine-lb image on this machine's Docker, with Pebble as the
# ACME CA (TestAgainstDocker): deploy, certificates, restarts, upgrade,
# refused configs, revert, safe mode. Then the migration from NPM
# (TestSideBySideAgainstDocker), with two whoami containers as NPM. Then
# certificates and alerts (TestCertificatesAgainstDocker), the
# firewall's events (TestWAFEventsAgainstDocker) and pushed virtual patch
# sets (TestPatchSetAgainstDocker), local patches (TestLocalPatchesAgainstDocker) and checks
# (TestWAFCheckAgainstDocker). Then TLS for
# tcp routes and the PROXY protocol (TestTCPTLSAgainstDocker), with a
# Pebble that validates HTTP-01 for real (names resolved by
# pebble-challtestsrv), Postgres and psql 18. Then backup backends across an
# upgrade and a downgrade (TestBackupsAcrossImages), with v0.3.1, the last
# release without them, as the old image. First of all, the container's limits
# and going back to the old one (TestSwapAgainstDocker). Needs Docker and Go; touches nothing
# but the containers, volumes and network it creates (all named lb-gw-*)
# and the docktrine-lb:gw-* tags.
#
# DOCKTRINE_LB_TEST_ONLY runs one phase: swap, main, tcp-tls or backups.
# With a DOCKTRINE_LB_TEST_NAME of its own (lb-gw by default) for each,
# phases can run at the same time.
#
#   lb/test-gateway.sh                # builds docktrine-lb:gw-a first
#   lb/test-gateway.sh IMAGE          # tests an image that already exists
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(dirname "$here")"
image="${1:-}"
pebble=ghcr.io/letsencrypt/pebble:2.8.0
challtestsrv=ghcr.io/letsencrypt/pebble-challtestsrv:2.8.0
postgres=postgres:16-alpine
psql=postgres:18-alpine
whoami=traefik/whoami:v1.10.3
busybox=busybox:1.37

p="${DOCKTRINE_LB_TEST_NAME:-lb-gw}"
tags=docktrine-lb:${p#lb-}
net=$p-net
# Under /dist (ignored by git), where the Docker daemon can see it
bin="$root/dist/$p-test"

cleanup() {
	docker rm -fv $p-lb $p-lb-old $p-forget $p-app $p-pebble $p-npm $p-npm-http $p-challtestsrv $p-postgres >/dev/null 2>&1 || true
	docker volume rm $p-data $p-tiers-data $p-admin >/dev/null 2>&1 || true
	docker network rm $net >/dev/null 2>&1 || true
	docker rmi $tags-b $tags-old $tags-exits $tags-forgets $tags-deaf >/dev/null 2>&1 || true
	rm -rf "$bin"
}
trap cleanup EXIT

if [ -z "$image" ]; then
	image=$tags-a
	docker build -q -t "$image" "$here" >/dev/null
fi
# The "new version" for the upgrade: the same image under another tag
image2=$tags-b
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

only="${DOCKTRINE_LB_TEST_ONLY:-}"
phase() { [ -z "$only" ] || [ "$only" = "$1" ]; }

if phase swap; then
# Three images that don't take over: one exits, one loses the saved config,
# one answers Docktrine but no visitor
bad_image() { printf 'FROM %s\n%s\n' "$image" "$2" | docker build -q -t "$tags-$1" - >/dev/null; }
bad_image exits 'ENTRYPOINT ["sh", "-c", "echo this one exits; exit 1"]'
bad_image forgets 'ENV XDG_CONFIG_HOME=/tmp'
bad_image deaf 'ENTRYPOINT ["sh", "-c", "printf \"%s\" \"$DEAF\" >/tmp/c.json; exec caddy run --config /tmp/c.json"]
ENV DEAF="{\"admin\":{\"config\":{\"persist\":false}},\"apps\":{\"http\":{\"servers\":{\"x\":{\"listen\":[\":8099\"]}}}}}"'
docker run --rm --network $net --user 0 \
	-v /var/run/docker.sock:/var/run/docker.sock \
	-v $p-admin:/run/docktrine-lb \
	-v "$bin":/bin-test:ro \
	-e DOCKTRINE_LB_TEST_IMAGE="$image" -e DOCKTRINE_LB_TEST_IMAGE2="$image2" \
	-e DOCKTRINE_LB_TEST_BAD_IMAGES="$tags-exits $tags-forgets $tags-deaf" \
	-e DOCKTRINE_LB_TEST_NETWORK=$net -e DOCKTRINE_LB_TEST_PREFIX=$p \
	"$busybox" /bin-test/gateway.test -test.run 'TestSwapAgainstDocker' -test.v ||
	{ docker logs --tail 40 $p-lb >&2; exit 1; }
# The next phase starts from nothing
docker rm -fv $p-lb >/dev/null
docker run --rm -v $p-data:/data "$busybox" rm -rf /data/caddy /data/config
fi

if phase main; then
docker run --rm --network $net --user 0 \
	-v /var/run/docker.sock:/var/run/docker.sock \
	-v $p-admin:/run/docktrine-lb \
	-v "$bin":/bin-test:ro \
	-e DOCKTRINE_LB_TEST_IMAGE="$image" -e DOCKTRINE_LB_TEST_IMAGE2="$image2" \
	-e DOCKTRINE_LB_TEST_NETWORK=$net -e DOCKTRINE_LB_TEST_PREFIX=$p \
	"$busybox" /bin-test/gateway.test -test.run 'TestAgainstDocker|TestSideBySideAgainstDocker|TestCertificatesAgainstDocker|TestWAFEventsAgainstDocker|TestWAFBlockAgainstDocker|TestPatchSetAgainstDocker|TestLocalPatchesAgainstDocker|TestWAFCheckAgainstDocker' -test.v ||
	{ docker logs --tail 40 $p-lb >&2; exit 1; }
fi

if phase tcp-tls; then
# TLS for tcp routes: a Pebble that checks HTTP-01 on port 80 for real,
# with challtestsrv answering every name with the load balancer's address
# (the test sets it), and a fresh load balancer
docker rm -fv $p-lb $p-pebble >/dev/null 2>&1 || true
docker volume rm $p-data $p-admin >/dev/null 2>&1 || true
docker pull -q $challtestsrv >/dev/null
docker pull -q $psql >/dev/null
docker run -d --name $p-challtestsrv --network $net --network-alias challtestsrv "$challtestsrv" \
	-defaultIPv6 "" -http01 "" -https01 "" -tlsalpn01 "" -doh "" >/dev/null
cat >"$bin/pebble.json" <<'JSON'
{"pebble": {"listenAddress": "0.0.0.0:14000", "managementListenAddress": "0.0.0.0:15000",
  "certificate": "test/certs/localhost/cert.pem", "privateKey": "test/certs/localhost/key.pem",
  "httpPort": 80, "tlsPort": 5001, "ocspResponderURL": "", "externalAccountBindingRequired": false}}
JSON
docker run -d --name $p-pebble --network $net --network-alias pebble -e PEBBLE_VA_NOSLEEP=1 \
	-v "$bin/pebble.json":/pebble.json:ro "$pebble" -config /pebble.json -dnsserver challtestsrv:8053 >/dev/null
docker run -d --name $p-postgres --network $net --network-alias postgres -e POSTGRES_PASSWORD=secret "$postgres" >/dev/null
docker volume create $p-data >/dev/null
docker run --rm -v $p-data:/data -v "$bin":/bin-test:ro "$busybox" cp /bin-test/pebble.minica.pem /data/
docker run --rm --network $net --network-alias tester --user 0 \
	-v /var/run/docker.sock:/var/run/docker.sock \
	-v $p-admin:/run/docktrine-lb \
	-v "$bin":/bin-test:ro \
	-e DOCKTRINE_LB_TEST_IMAGE="$image" -e DOCKTRINE_LB_TEST_STRICT_PEBBLE=1 \
	-e DOCKTRINE_LB_TEST_NETWORK=$net -e DOCKTRINE_LB_TEST_PREFIX=$p \
	"$busybox" /bin-test/gateway.test -test.run 'TestTCPTLSAgainstDocker' -test.v ||
	{ docker logs --tail 60 $p-lb >&2; docker logs --tail 20 $p-pebble >&2; exit 1; }
fi

# Backups, across images. The release is only published for amd64: elsewhere,
# build it from its tag
if phase backups; then
old=ghcr.io/zeptile/docktrine-lb:v0.3.1
if docker pull -q "$old" >/dev/null 2>&1; then
	docker tag "$old" $tags-old
else
	mkdir "$bin/old"
	git -C "$root" archive v0.3.1 lb | tar -x -C "$bin/old"
	docker build -q -t $tags-old "$bin/old/lb" >/dev/null
fi
docker rm -fv $p-lb >/dev/null 2>&1 || true
# What the installer runs before a downgrade
forget="$(sed -n "s/^LB_FORGET='\(.*\)'$/\1/p" "$root/scripts/install-server.sh")"
docker run --rm --network $net --user 0 \
	-v /var/run/docker.sock:/var/run/docker.sock \
	-v $p-admin:/run/docktrine-lb \
	-v "$bin":/bin-test:ro \
	-e DOCKTRINE_LB_TEST_IMAGE="$image" -e DOCKTRINE_LB_TEST_OLD_IMAGE=$tags-old \
	-e DOCKTRINE_LB_TEST_FORGET="$forget" \
	-e DOCKTRINE_LB_TEST_NETWORK=$net -e DOCKTRINE_LB_TEST_PREFIX=$p \
	"$busybox" /bin-test/gateway.test -test.run 'TestBackupsAcrossImages' -test.v ||
	{ docker logs --tail 40 $p-lb >&2; exit 1; }
fi
