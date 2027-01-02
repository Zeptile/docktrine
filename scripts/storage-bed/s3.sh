#!/usr/bin/env bash
# Runs the tests of internal/storage against three real S3 servers on this
# machine, all at once: stand-ins for outside S3, never a real provider. What
# it starts is removed at the end.
#
#   s3.sh                 # all tests
#   s3.sh -run Sweep -v   # or what `go test` takes
#
#   PREFIX=storage-s3     # names of the containers
#   PORT=3900             # the first of three ports, on 127.0.0.1
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
prefix="${PREFIX:-storage-s3}" port="${PORT:-3900}"
work="$(mktemp -d)"
export AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_REGION=test-1
AWS_ACCESS_KEY_ID="GK$(openssl rand -hex 12)" AWS_SECRET_ACCESS_KEY="$(openssl rand -hex 32)"

clean() {
	docker rm -fv "$prefix-versity" "$prefix-garage" "$prefix-seaweedfs" >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap clean EXIT

start() { # start NAME PORT ARGUMENTS OF docker run
	local name="$1" at="$2"
	shift 2
	docker run -d --name "$prefix-$name" --memory 1g -p "127.0.0.1:$at" "$@" >/dev/null
}

cat >"$work/garage.toml" <<TOML
metadata_dir = "/tmp/meta"
data_dir = "/tmp/data"
db_engine = "lmdb"
replication_factor = 1
rpc_bind_addr = "127.0.0.1:3901"
rpc_secret = "$(openssl rand -hex 32)"
[s3_api]
s3_region = "$AWS_REGION"
api_bind_addr = "0.0.0.0:3900"
TOML
cat >"$work/seaweedfs.json" <<JSON
{"identities": [{"name": "test", "actions": ["Admin", "Read", "Write", "List", "Tagging"],
  "credentials": [{"accessKey": "$AWS_ACCESS_KEY_ID", "secretKey": "$AWS_SECRET_ACCESS_KEY"}]}]}
JSON
chmod -R a+rX "$work"

start versity "$port:7070" --entrypoint sh "${VERSITY:-versity/versitygw:v1.12.0}" -c \
	"mkdir -p /data /versions; exec \$(command -v versitygw || echo /usr/local/bin/versitygw) --region $AWS_REGION --access $AWS_ACCESS_KEY_ID --secret $AWS_SECRET_ACCESS_KEY posix --versioning-dir /versions /data"
start garage "$((port + 1)):3900" -v "$work/garage.toml:/etc/garage.toml:ro" --tmpfs /tmp \
	-e GARAGE_DEFAULT_ACCESS_KEY="$AWS_ACCESS_KEY_ID" -e GARAGE_DEFAULT_SECRET_KEY="$AWS_SECRET_ACCESS_KEY" \
	"${GARAGE:-dxflrs/garage:v2.6.0}" /garage server --single-node --default-access-key
start seaweedfs "$((port + 2)):8333" -v "$work/seaweedfs.json:/s3.json:ro" --entrypoint weed "${SEAWEEDFS:-chrislusf/seaweedfs:4.60}" \
	server -dir=/data -volume.max=0 -master.volumeSizeLimitMB=64 -filer -s3 -s3.config=/s3.json

(cd "$here/../.." && go test -c -o "$work/storage.test" ./internal/storage)
for n in 0 1 2; do
	for _ in $(seq 60); do
		# Any answer will do: without a key it's a refusal
		curl -s -o /dev/null -m 2 "http://127.0.0.1:$((port + n))/" && break
		sleep 0.5
	done
done
until docker exec "$prefix-garage" /garage key allow --create-bucket "$AWS_ACCESS_KEY_ID" >/dev/null 2>&1; do
	[ "$SECONDS" -lt 60 ] || { docker logs "$prefix-garage" 2>&1 | tail -20; exit 1; }
	sleep 0.5
done

try() { # try NAME PORT CAN LOCKS: what it should turn out to be able to do
	local name="$1" at="$2" can="$3" locks="$4"
	shift 4
	(cd "$here/../../internal/storage" && DOCKTRINE_STORAGE_S3_TEST="http://127.0.0.1:$at" DOCKTRINE_STORAGE_S3_CAN="$can" \
		DOCKTRINE_STORAGE_S3_LOCKS="$locks" "$work/storage.test" -test.timeout 8m "$@") >"$work/$name.log" 2>&1
}
arguments=()
for a in "$@"; do
	case "$a" in -test.*) ;; -*) a="-test.${a#-}" ;; esac
	arguments+=("$a")
done
[ $# -gt 0 ] || arguments=(-test.run StandIn)
declare -A running
try versity "$port" "ranges large links put_new" yes "${arguments[@]}" & running[versity]=$!
# It says yes to writing only if it isn't there, and to locks
try garage "$((port + 1))" "ranges large links" "" "${arguments[@]}" & running[garage]=$!
# It makes a bucket that isn't there when something is written to it
DOCKTRINE_STORAGE_S3_MAKES_BUCKETS=1 try seaweedfs "$((port + 2))" "ranges large links put_new" yes "${arguments[@]}" & running[seaweedfs]=$!
failed=0
for name in versity garage seaweedfs; do
	wait "${running[$name]}" && result=ok || result=FAILED failed=1
	echo "== $name: $result"
	cat "$work/$name.log"
done
exit $failed
