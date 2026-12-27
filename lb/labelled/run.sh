#!/usr/bin/env bash
# Makes the labelled events: the traffic of this folder, through a real
# docktrine-lb in detect and in block. See README.md. Needs Docker, Go, Node,
# and Playwright with its Chromium (PLAYWRIGHT: its folder in a node_modules).
# Touches nothing but what it creates (all named lb-labelled-*).
#
#   lb/labelled/run.sh                # builds the gateway with evidence.patch
#   lb/labelled/run.sh IMAGE          # an image that records the evidence itself
#
# OUT (dist/labelled) gets detect.jsonl.gz and block.jsonl.gz, and the -few
# ones that events/ has: one attack per rule where the others have them all. PORT (18001) is
# the gateway's on this machine, for the browser. PARANOIA is 1.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
lb="$(dirname "$here")"
root="$(dirname "$lb")"
image="${1:-}"
out="${OUT:-$root/dist/labelled}"
port="${PORT:-18001}"
p=lb-labelled

cleanup() {
	docker rm -fv $p-detect $p-block $p-app >/dev/null 2>&1 || true
	docker volume rm $p-detect $p-block >/dev/null 2>&1 || true
	docker network rm $p >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup
mkdir -p "$out"

if [ -z "$image" ]; then
	image=docktrine-lb:labelled
	rm -rf "${out:?}/lb"
	mkdir -p "$out/lb"
	cp -r "$lb/Dockerfile" "$lb/.dockerignore" "$lb/docktrine" "$lb/patches" "$out/lb"
	patch -s -p1 -d "$out/lb" <"$here/evidence.patch"
	docker build -q -t "$image" "$out/lb" >/dev/null
	# Or go test ./... would find its packages
	rm -rf "${out:?}/lb"
fi

(cd "$root" && CGO_ENABLED=0 go build -o "$out/labelled" ./lb/labelled)
# The rule set's own tests, of the version the gateway has
version="$(sed -n 's/^ARG CRS_VERSION=//p' "$lb/Dockerfile")"
tests="$(go mod download -json "github.com/corazawaf/coraza-coreruleset/crs/tests/v4@$version" | sed -n 's/^\t"Dir": "\(.*\)",$/\1/p')"

docker network create $p >/dev/null
docker run -d --name $p-app --network $p --network-alias app -v "$out/labelled:/labelled:ro" busybox:1.37 /labelled app >/dev/null

# One after the other: a visitor's address is theirs in both
for mode in detect block; do
	: >"$out/$mode.labels"
	: >"$out/$mode.events"
	docker run -d --name $p-$mode --network $p --network-alias $mode -p "127.0.0.1:$port:80" \
		-v $p-$mode:/run/docktrine-lb -v /tmp "$image" >/dev/null
	routes=
	for host in shop api spa login; do
		routes+='{"match": [{"host": ["'$host'.example.com"]}], "terminal": true, "handle": [
			{"handler": "docktrine_waf", "route": "'$host'", "mode": "'$mode'", "paranoia": '${PARANOIA:-1}'},
			{"handler": "reverse_proxy", "upstreams": [{"dial": "app:8080"}]}]},'
	done
	config='{"apps": {"http": {"servers": {"main": {"listen": [":80"], "automatic_https": {"disable": true},
		"trusted_proxies": {"source": "static", "ranges": ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]},
		"routes": ['${routes%,}']}}}}}'
	docker run --rm --network none --user 0 -v $p-$mode:/run/docktrine-lb curlimages/curl:8.11.1 -sS --fail-with-body \
		--retry 20 --retry-delay 1 --retry-all-errors --unix-socket /run/docktrine-lb/admin.sock \
		-H 'Content-Type: application/json' -d "$config" http://lb/load
	echo "== $mode"
	node "$here/browse.mjs" "$port" "$out/$mode.labels"
	docker run --rm --network $p --user 0 -v $p-$mode:/run/docktrine-lb -v "$out:/out" \
		-v "$tests:/tests:ro" -v "$here/scanners.txt:/scanners.txt:ro" -v "$lb/patches/corpus/ordinary.json:/ordinary.json:ro" \
		busybox:1.37 /out/labelled send -gateway $mode:80 -tests /tests -scanners /scanners.txt -corpus /ordinary.json \
		-labels /out/$mode.labels -out /out/$mode.events
	"$out/labelled" events -labels "$out/$mode.labels" -in "$out/$mode.events" -out "$out/$mode.jsonl.gz"
	"$out/labelled" events -labels "$out/$mode.labels" -in "$out/$mode.events" -out "$out/$mode-few.jsonl.gz" -few 1
	docker rm -fv $p-$mode >/dev/null
done
ls -l "$out"/*.gz
