#!/usr/bin/env bash
# Large files in the engine of a test bed: PostgreSQL with pgBackRest, set up as
# Docktrine does, and image layers of gigabytes. They run on node 4, and the
# engine on nodes 1 to 3 (engines.sh up garage safe 1 2 3).
#
#   large.sh front                 # TLS and a way around a node that is away, on node 4
#   large.sh pg up MB              # a database of about so many MB
#   large.sh pg backup full|incr [KIND]   # KIND happens 3 s into it (below)
#   large.sh pg restore            # into a new place, and compare with the live one
#   large.sh pg away SECONDS       # the log can't be archived for so long
#   large.sh pg verify             # pgBackRest reads all it has in the engine
#   large.sh image up              # a registry (distribution) that keeps its files in the engine
#   large.sh image push MB         # one layer of so many MB with docker push, and pulled again
#   large.sh image blob MB [KIND]  # one layer with curl: sent, put in its place, read
#   large.sh image check           # every layer again, against its checksum
#   large.sh image links           # links that work for some seconds, straight to the engine
#   large.sh parts                 # uploads that were begun and never finished
#   large.sh down
#
# KIND is one (node 2 loses power), first (node 1, which all requests go to),
# all (every node of the engine loses power) or client (pgBackRest or the
# registry is killed). It happens AFTER (3) seconds, or with WHEN=placing once
# the layer was sent and is being copied to its place.
#
# pgBackRest only speaks TLS, and Garage has none, so both engines are behind
# the same proxy (Caddy).
# The registry sends a layer, then has the engine copy it to its place in parts
# of 32 MB, COPIES (100, as it comes) at a time.
# Settings: POSTGRES, REGISTRY, CADDY and DBTOOLS (images).
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
export PREFIX="${PREFIX:-storage-bed}"
number="$(grep -o '[0-9]*$' <<<"$PREFIX" || true)"
net="${NET:-172.30.$((10#${number:-0} % 256))}"
work="${WORK:-/tmp/$PREFIX}"
postgres="${POSTGRES:-postgres:17-trixie}"
registry="${REGISTRY:-registry:3}"
caddy="${CADDY:-caddy:2}"
dbtools="${DBTOOLS:-docktrine-dbtools:dev}"
app=4
front="$net.1$app"

# The bed's own key, as in engines.sh
key=GK0123456789abcdef01234567
secret=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef

die() { echo "large.sh: $*" >&2; exit 1; }
on() { docker exec -i "$PREFIX-n$1" on "${@:2}"; }
there() { on "$app" bash -s "$@"; } # a script on node 4, from standard input
now() { date +%s%3N; }
mkdir -p "$work/logs"
engine="$(cut -d' ' -f1 "$work/engine" 2>/dev/null || true)"
[ -n "$engine" ] || die "no engine is up: engines.sh up garage safe 1 2 3"

room() { # a full disk here freezes every node
	local free
	on "$app" sh -c 'sync; fstrim /data; fstrim /' </dev/null
	free="$(docker run --rm -v "$PREFIX-n$app:/bed:ro" --entrypoint df "$(docker inspect -f '{{.Config.Image}}' "$PREFIX-n$app")" -Pm /bed | awk 'END {print $4}')"
	[ "$free" -ge $((10000 + $1)) ] || die "only $free MB free on this machine: take the bed down (bed.sh down) and up again"
}

strike() { # strike KIND WHAT: what goes wrong while something runs
	if [ "${WHEN:-}" = placing ]; then
		on "$app" timeout 120 sh -c 'until [ -e /tmp/placing ]; do sleep 0.1; done; sleep 0.5' </dev/null || true
	else
		sleep "${AFTER:-3}"
	fi
	case "$1" in
	one) "$here/bed.sh" cut 2; sleep 15; "$here/bed.sh" start 2 ;;
	first) "$here/bed.sh" cut 1; sleep 15; "$here/bed.sh" start 1 ;;
	all) "$here/bed.sh" cut 1 2 3; "$here/bed.sh" start 1 2 3 ;;
	client)
		if [ "$2" = pg ]; then on "$app" pkill -KILL -x pgbackrest </dev/null
		else on "$app" sh -c 'docker kill registry && sleep 1 && docker start registry' </dev/null; fi
		;;
	*) die "$1?" ;;
	esac >/dev/null
}

front() {
	local port=3900
	[ "$engine" = garage ] || port=8333
	there "$front" "$port" "$net" "$caddy" <<-'EOS'
		set -e
		mkdir -p /etc/front && cd /etc/front
		[ -e key.pem ] || openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 30 -subj /CN=front \
			-addext "subjectAltName=IP:$1" -keyout key.pem -out cert.pem 2>/dev/null
		chmod 644 key.pem
		# Without a key both engines answer 403, so that says they are there
		cat >Caddyfile <<-CADDY
			{
				auto_https off
			}
			(engine) {
				reverse_proxy $3.11:$2 $3.12:$2 $3.13:$2 {
					lb_policy first
					lb_try_duration 10s
					health_uri /
					health_status 403
					health_interval 1s
					health_timeout 2s
					transport http {
						dial_timeout 2s
					}
				}
			}
			https://$1:8443 {
				tls /etc/front/cert.pem /etc/front/key.pem
				import engine
			}
			http://$1:8080 {
				import engine
			}
		CADDY
		docker rm -f front >/dev/null 2>&1 || true
		docker run -d --name front --network host -v /etc/front:/etc/front:ro "$4" caddy run --config /etc/front/Caddyfile >/dev/null
		for _ in $(seq 20); do
			[ "$(curl -s -o /dev/null -w '%{http_code}' --cacert cert.pem "https://$1:8443/")" = 403 ] && exit
			sleep 0.5
		done
		echo "the proxy doesn't reach the engine" >&2
		exit 1
	EOS
}

# --- PostgreSQL

# run ARGUMENTS...: pgBackRest in a helper beside the database, as Docktrine does
backrest='backrest() { docker run --rm --name "helper-$RANDOM" --network host --user postgres --memory 512m -v pg:/var/lib/postgresql/data -v pg-run:/var/run/postgresql \
	-v tools:/opt/docktrine:ro -v /etc/pg:/etc/pg:ro "${extra[@]}" '"$postgres"' /opt/docktrine/pgbackrest --config=/etc/pg/pgbackrest.conf --stanza=main "$@"; }
extra=(); sql() { docker exec pg psql -U postgres -XAtqc "$1"; }'

pg_up() {
	local mb="${1:-}"
	[[ "$mb" =~ ^[0-9]+$ ]] || die "pg up takes MB"
	# As internal/managed/postgres/s3.go and snapshots.go write it
	on "$app" sh -c 'mkdir -p /etc/pg && cat >/etc/pg/pgbackrest.conf && cp /etc/front/cert.pem /etc/pg/ca.crt && chmod 644 /etc/pg/*' <<-EOF
		[global]
		repo1-type=s3
		repo1-path=/pg
		repo1-s3-endpoint=$front
		repo1-storage-port=8443
		repo1-s3-region=garage
		repo1-s3-bucket=files
		repo1-s3-uri-style=path
		repo1-s3-key=$key
		repo1-s3-key-secret=$secret
		repo1-storage-ca-file=/etc/pg/ca.crt
		repo1-cipher-type=aes-256-cbc
		repo1-cipher-pass=only-for-the-bed
		repo1-retention-full-type=time
		repo1-retention-full=7
		repo1-bundle=y
		repo1-block=y
		compress-type=zst
		process-max=2
		start-fast=y
		io-timeout=30
		archive-async=y
		spool-path=/var/run/postgresql/spool
		lock-path=/var/run/postgresql/lock
		log-level-file=off
		log-level-console=off
		log-level-stderr=error
		[main]
		pg1-path=/var/lib/postgresql/data
		pg1-socket-path=/var/run/postgresql
		pg1-user=postgres
	EOF
	{ echo "$backrest"; cat <<-'EOS'; } | there "$mb" "$dbtools" "$postgres"
		set -e
		docker rm -fv pg >/dev/null 2>&1 || true
		docker volume rm -f pg pg-run restored >/dev/null
		docker run --rm --network none -v tools:/opt/docktrine "$2"
		mkdir -p /data/pg && rm -rf /data/pg/*
		mkdir -p /data/pg/live /data/pg/restored && chown -R 999:999 /data/pg
		docker volume create -d local -o type=none -o o=bind -o device=/data/pg/live pg >/dev/null
		docker volume create -d local -o type=none -o o=bind -o device=/data/pg/restored restored >/dev/null
		docker run -d --name pg --network host --shm-size 128m -e POSTGRES_HOST_AUTH_METHOD=trust -v pg:/var/lib/postgresql/data -v pg-run:/var/run/postgresql \
			-v tools:/opt/docktrine:ro -v /etc/pg:/etc/pg:ro "$3" \
			-c archive_mode=on -c archive_timeout=60s -c max_wal_size=512MB \
			-c "archive_command=[ ! -e /var/lib/postgresql/data/archive.on ] || /opt/docktrine/pgbackrest --config=/etc/pg/pgbackrest.conf --stanza=main --io-timeout=10 archive-push %p" >/dev/null
		until docker exec pg psql -h 127.0.0.1 -U postgres -qc 'SELECT 1' >/dev/null 2>&1; do sleep 0.5; done
		# A third compresses well, the rest doesn't at all
		docker exec pg pgbench -U postgres -i -q -s $(($1 / 45)) postgres >/dev/null 2>&1
		sql "CREATE EXTENSION pgcrypto"
		sql "CREATE TABLE noise AS SELECT i, (SELECT string_agg(gen_random_bytes(1000), '') FROM generate_series(1, 100) WHERE i > 0) b FROM generate_series(1, $(($1 * 20 / 3))) i"
		sql "CREATE TABLE ledger (n bigserial PRIMARY KEY, at timestamptz DEFAULT clock_timestamp())"
		sql "INSERT INTO ledger SELECT FROM generate_series(1, 100)"
		backrest stanza-create
		docker exec pg touch /var/lib/postgresql/data/archive.on
		sql "CHECKPOINT"
		echo "a database of $(sql "SELECT pg_size_pretty(pg_database_size('postgres'))"), archived to the engine"
	EOS
}

pg_backup() {
	local type="${1:-}" kind="${2:-}"
	[[ "$type" =~ ^(full|incr)$ ]] || die "pg backup takes full or incr"
	[ -z "$kind" ] || { strike "$kind" pg & }
	{ echo "$backrest"; cat <<-'EOS'; } | there "$type" || true
		sql "INSERT INTO ledger SELECT FROM generate_series(1, 100)"
		began=$(date +%s%3N)
		out=$(backrest --type=$1 backup 2>&1); code=$?
		echo "$1 backup: $([ $code = 0 ] && echo done || echo "failed ($code)") in $(($(date +%s%3N) - began)) ms. $(tr '\n' ' ' <<<"$out" | cut -c1-300)"
		backrest --output=json info | jq -r '.[0].backup[-1] | select(.) | "  the newest: \(.label), \(.info.size / 1e6 | floor) MB, of which \(.info.repository.delta / 1e6 | floor) MB sent"'
	EOS
	wait
}

pg_restore() {
	{ echo "$backrest"; cat <<-'EOS'; } | there "$postgres"
		set -e
		sums="SELECT (SELECT md5(string_agg(md5(b), '' ORDER BY i)) FROM noise), (SELECT count(*) || ' ' || sum(abalance) FROM pgbench_accounts), (SELECT count(*) || ' ' || max(n) FROM ledger)"
		sql "INSERT INTO ledger SELECT FROM generate_series(1, 100)"
		want=$(sql "$sums")
		sql "SELECT pg_switch_wal()" >/dev/null
		for _ in $(seq 120); do
			[ "$(sql "SELECT count(*) FROM pg_ls_archive_statusdir() WHERE name ~ '\.ready$'")" = 0 ] && break
			sleep 0.5
		done
		rm -rf /data/pg/restored/*; chmod 700 /data/pg/restored
		began=$(date +%s%3N)
		extra=(-v restored:/restored)
		backrest --pg1-path=/restored --archive-mode=off restore
		took=$(($(date +%s%3N) - began))
		docker run -d --name restored -e PGDATA=/restored -v restored:/restored -v tools:/opt/docktrine:ro -v /etc/pg:/etc/pg:ro --network host \
			"$1" -c port=5433 -c archive_mode=off -c unix_socket_directories=/tmp >/dev/null
		trap 'docker rm -fv restored >/dev/null; rm -rf /data/pg/restored/*' EXIT
		for _ in $(seq 240); do
			[ "$(docker exec restored psql -h /tmp -p 5433 -U postgres -XAtqc 'SELECT pg_is_in_recovery()' 2>/dev/null)" = f ] && break
			[ "$(docker inspect -f '{{.State.Running}}' restored)" = true ] || { docker logs --tail 8 restored; exit 1; }
			sleep 0.5
		done
		all=$(($(date +%s%3N) - began))
		got=$(docker exec restored psql -h /tmp -p 5433 -U postgres -XAtqc "$sums") || docker logs --tail 5 restored
		if [ "$got" = "$want" ]; then echo "restored in $took ms, open after $all ms, the same as the live one"
		else echo "WRONG: live $want, restored $got"; exit 1; fi
	EOS
}

pg_away() { # the log waits on the database's disk
	local seconds="${1:-}" n
	[[ "$seconds" =~ ^[0-9]+$ ]] || die "pg away takes seconds"
	for n in 1 2 3; do on $n docker pause engine </dev/null >/dev/null & done; wait
	{ echo "$backrest"; cat <<-'EOS'; } | there "$seconds"
		end=$(($(date +%s) + $1)) rows=0
		while [ $(date +%s) -lt $end ]; do
			sql "INSERT INTO ledger SELECT FROM generate_series(1, 20000)" && rows=$((rows + 20000))
			sleep 0.5
		done
		echo "away for $1 s: $rows rows confirmed, $(sql "SELECT count(*) FROM pg_ls_archive_statusdir() WHERE name ~ '\.ready$'") pieces wait, pg_wal has $(du -sm /data/pg/live/pg_wal | cut -f1) MB"
	EOS
	for n in 1 2 3; do on $n docker unpause engine </dev/null >/dev/null & done; wait
	{ echo "$backrest"; cat <<-'EOS'; } | there
		began=$(date +%s)
		while [ "$(sql "SELECT count(*) FROM pg_ls_archive_statusdir() WHERE name ~ '\.ready$'")" != 0 ]; do
			[ $(($(date +%s) - began)) -lt 150 ] || { echo "still waiting"; exit 1; }
			sleep 1
		done
		echo "all of it archived $(($(date +%s) - began)) s after it was back"
	EOS
}

pg_verify() {
	{ echo "$backrest"; echo 'out=$(backrest --output=text --verbose verify 2>&1); echo "verify: code $?"; echo "$out" | grep -vE "^ *$" | head -40'; } | there
}

# --- the registry

image_up() {
	there "$front" "$key" "$secret" "$registry" "${COPIES:-100}" <<-'EOS'
		docker rm -fv registry >/dev/null 2>&1
		docker run -d --name registry --network host -e OTEL_TRACES_EXPORTER=none -e REGISTRY_STORAGE=s3 -e REGISTRY_STORAGE_S3_REGION=garage -e REGISTRY_STORAGE_S3_BUCKET=files \
			-e "REGISTRY_STORAGE_S3_REGIONENDPOINT=http://$1:8080" -e REGISTRY_STORAGE_S3_FORCEPATHSTYLE=true -e REGISTRY_STORAGE_S3_SECURE=false \
			-e "REGISTRY_STORAGE_S3_ACCESSKEY=$2" -e "REGISTRY_STORAGE_S3_SECRETKEY=$3" -e REGISTRY_STORAGE_S3_ROOTDIRECTORY=/registry \
			-e "REGISTRY_STORAGE_S3_MULTIPARTCOPYMAXCONCURRENCY=$5" -e REGISTRY_STORAGE_DELETE_ENABLED=true -e REGISTRY_HEALTH_STORAGEDRIVER_ENABLED=false "$4" >/dev/null
		for _ in $(seq 20); do curl -sf http://127.0.0.1:5000/v2/ >/dev/null && exit; sleep 0.5; done
		docker logs --tail 5 registry; exit 1
	EOS
}

image_push() {
	local mb="${1:-}"
	[[ "$mb" =~ ^[0-9]+$ ]] || die "image push takes MB"
	there "$mb" <<-'EOS'
		set -e
		mkdir -p /data/image && cd /data/image && rm -rf ./*
		trap 'rm -rf /data/image' EXIT
		head -c ${1}M /dev/urandom >layer
		want=$(sha256sum <layer)
		printf 'FROM scratch\nCOPY layer /layer\n' >Dockerfile
		DOCKER_BUILDKIT=0 docker build -q -t 127.0.0.1:5000/big:$1 . >/dev/null 2>&1
		rm layer
		began=$(date +%s%3N)
		docker push -q 127.0.0.1:5000/big:$1 >/dev/null
		pushed=$(($(date +%s%3N) - began))
		docker rmi 127.0.0.1:5000/big:$1 >/dev/null
		docker builder prune -af >/dev/null 2>&1 || true
		began=$(date +%s%3N)
		docker pull -q 127.0.0.1:5000/big:$1 >/dev/null
		pulled=$(($(date +%s%3N) - began))
		docker create --name big 127.0.0.1:5000/big:$1 x >/dev/null
		got=$(docker cp big:/layer - | tar -xO | sha256sum)
		docker rm big >/dev/null; docker rmi 127.0.0.1:5000/big:$1 >/dev/null
		[ "$got" = "$want" ] && echo "docker push of $1 MB: $pushed ms, docker pull: $pulled ms, the same" || { echo "WRONG: another layer came back"; exit 1; }
	EOS
}

image_blob() {
	local mb="${1:-}" kind="${2:-}"
	[[ "$mb" =~ ^[0-9]+$ ]] || die "image blob takes MB"
	# A new one each time: the registry doesn't store again what it has
	on "$app" sh -c "head -c ${mb}M /dev/urandom >/data/blob; sha256sum </data/blob >/data/blob.sum" </dev/null
	on "$app" rm -f /tmp/placing </dev/null
	[ -z "$kind" ] || { strike "$kind" registry & }
	there "$mb" <<-'EOS' || true
		at=http://127.0.0.1:5000/v2/blob digest=sha256:$(cut -d' ' -f1 /data/blob.sum) size=$(($1 << 20))
		ms() { echo $(($(date +%s%3N) - began)); }
		# Each try goes on from what the registry says it has
		began=$(date +%s%3N) tries=0 from=0
		location=$(curl -s -D - -o /dev/null -X POST $at/blobs/uploads/ | tr -d '\r' | sed -n 's/^[Ll]ocation: //p')
		while [ "$from" -lt $size ] && [ $tries -lt 30 ]; do
			tries=$((tries + 1))
			answer=$(tail -c +$((from + 1)) /data/blob | curl -s -D - -o /dev/null -X PATCH -H 'Content-Type: application/octet-stream' -H "Content-Range: $from-$((size - 1))" \
				-H "Content-Length: $((size - from))" -T - "$location" | tr -d '\r')
			if grep -q '^HTTP/1.1 202' <<<"$answer"; then location=$(sed -n 's/^[Ll]ocation: //p' <<<"$answer"); from=$size; break; fi
			for _ in $(seq 30); do
				sleep 1
				answer=$(curl -s -m 20 -D - -o /dev/null "$location" | tr -d '\r')
				grep -q '^HTTP/1.1 204' <<<"$answer" && break
			done
			grep -q '^HTTP/1.1 204' <<<"$answer" || { echo "the upload is gone: $(head -1 <<<"$answer")"; break; }
			location=$(sed -n 's/^[Ll]ocation: //p' <<<"$answer")
			from=$(sed -n 's/^[Rr]ange: 0-//p' <<<"$answer"); [ "${from:-0}" = 0 ] || from=$((from + 1))
			went_on="$went_on $((from >> 20))"
		done
		sent=$(ms); began=$(date +%s%3N)
		touch /tmp/placing
		case "$location" in *\?*) put="$location&digest=$digest" ;; *) put="$location?digest=$digest" ;; esac
		for again in 1 2 3; do # as docker push does
			code=$(curl -s -o /tmp/put -w '%{http_code}' -X PUT "$put")
			[ "$code" != 201 ] || break
			echo "  asked for its place, try $again: $code $(head -c 200 /tmp/put)"
			sleep 15
		done
		placed=$(ms)
		echo "$1 MB sent in $sent ms ($tries tries${went_on:+, went on from MB$went_on}), put in its place in $placed ms: $code $([ $code = 201 ] || head -c 300 /tmp/put)"
		[ $code = 201 ] || exit 1
		began=$(date +%s%3N)
		got=$(curl -sL $at/blobs/$digest | sha256sum | cut -d' ' -f1)
		[ sha256:$got = $digest ] && echo "read straight from the engine in $(ms) ms, the same" || echo "WRONG: read $got"
	EOS
	wait
}

image_check() { # every layer the engine has, against the checksum in its name
	local path want got good=0 bad=0
	for path in $(curl -s "$(signed GET /files "list-type=2&prefix=registry/docker/registry/v2/blobs/" 60)" | grep -o '<Key>[^<]*' | cut -c6-); do
		want="$(basename "$(dirname "$path")")"
		got="$(curl -s "$(signed GET "/files/$path" "" 60)" | sha256sum | cut -d' ' -f1)"
		if [ "$got" = "$want" ]; then good=$((good + 1)); else bad=$((bad + 1)); echo "WRONG: $path"; fi
	done
	echo "$good layers read again, good; $bad wrong"
	[ $bad = 0 ]
}

signed() { # signed METHOD PATH QUERY SECONDS [HEADER-TO-SIGN]: a link, as the gateway would give a node
	python3 -I - "$front:8080" "$key" "$secret" "$@" <<-'EOF'
		import sys, hmac, hashlib, datetime
		from urllib.parse import quote
		host, key, secret, method, path, query, seconds = sys.argv[1:8]
		t = datetime.datetime.now(datetime.timezone.utc); day = t.strftime("%Y%m%d"); stamp = t.strftime("%Y%m%dT%H%M%SZ")
		scope = f"{day}/garage/s3/aws4_request"
		q = {"X-Amz-Algorithm": "AWS4-HMAC-SHA256", "X-Amz-Credential": f"{key}/{scope}", "X-Amz-Date": stamp, "X-Amz-Expires": seconds, "X-Amz-SignedHeaders": "host"}
		for part in filter(None, query.split("&")):
		    k, _, v = part.partition("="); q[k] = v
		qs = "&".join(f"{quote(k, safe='-_.~')}={quote(v, safe='-_.~')}" for k, v in sorted(q.items()))
		canonical = "\n".join([method, path, qs, f"host:{host}", "", "host", "UNSIGNED-PAYLOAD"])
		text = "\n".join(["AWS4-HMAC-SHA256", stamp, scope, hashlib.sha256(canonical.encode()).hexdigest()])
		k = ("AWS4" + secret).encode()
		for part in (day, "garage", "s3", "aws4_request", text):
		    k = hmac.new(k, part.encode(), hashlib.sha256).digest()
		print(f"http://{host}{path}?{qs}&X-Amz-Signature={k.hex()}")
	EOF
}

image_links() {
	local link other put
	code() { curl -s -m 20 -o /dev/null -w '%{http_code}' "$@"; }
	tell() { printf '  %-52s %s\n' "$1" "$2"; }
	put="$(signed PUT /files/links/one "" 60)"
	tell "writing with a link (200)" "$(code -X PUT --data-binary "$(seq 1000)" "$put")"
	link="$(signed GET /files/links/one "" 5)"
	tell "reading with a link for 5 s (200)" "$(code "$link")"
	tell "a part of it (206)" "$(code -H 'Range: bytes=10-19' "$link")"
	tell "asking only for its size with a link to read (403)" "$(code -I "$link")"
	tell "writing with a link to read (403)" "$(code -X PUT -d no "$link")"
	tell "deleting with a link to read (403)" "$(code -X DELETE "$link")"
	other="${link/links\/one/links\/two}"
	tell "another file with it (403)" "$(code "$other")"
	tell "made to last longer (403)" "$(code "${link/Expires=5/Expires=5000}")"
	sleep 7
	tell "after 7 s (403)" "$(code "$link")"
	link="$(signed GET /files/links/one "" 604801)"
	tell "a link for more than 7 days (400 or 403)" "$(code "$link")"
}

parts() { # begins one and leaves it: it must be on the list, until it is ended
	local answer id
	id="$(curl -s -X POST "$(signed POST /files/parts/left "uploads=" 60)" | sed -nE 's#.*<UploadId>([^<]*)<.*#\1#p')"
	head -c 20000000 /dev/urandom | curl -s -o /dev/null -w 'a part of 20 MB: %{http_code}\n' -X PUT --data-binary @- "$(signed PUT /files/parts/left "partNumber=1&uploadId=$id" 60)"
	answer="$(curl -s -m 60 "$(signed GET /files "uploads=" 60)")"
	echo "uploads never finished: $(grep -o '<Key>[^<]*' <<<"$answer" | wc -l) $(grep -o '<Key>[^<]*' <<<"$answer" | sed 's/<Key>/  /' | cut -c1-120 | head -5 | tr '\n' ' ')"
	[ "$engine" != garage ] || "$here/engines.sh" tool 1 bucket info files | grep -iE 'size|objects|unfinished|multipart' || true
	curl -s -o /dev/null -w 'ended: %{http_code}\n' -X DELETE "$(signed DELETE /files/parts/left "uploadId=$id" 60)"
}

down() {
	there <<-'EOS'
		docker rm -fv front registry pg restored big >/dev/null 2>&1
		docker volume rm -f pg pg-run restored tools >/dev/null 2>&1
		rm -rf /data/pg /data/blob* /data/image /etc/pg /etc/front
		sync
	EOS
}

command="${1:-}"
[ $# = 0 ] || shift
case "$command ${1:-}" in
"pg up" | "image push" | "image blob") room $((${2:-0} * 4)) ;;& # three copies, and the file itself
"pg up" | "pg backup" | "pg restore" | "pg away" | "pg verify" | "image up" | "image push" | "image blob" | "image check" | "image links")
	"${command}_$1" "${@:2}"
	;;
"front " | "parts " | "down ") "$command" ;;
*)
	sed -n '/^# *large.sh front/,/^set/{/^set/d;s/^# \{0,1\}//;p}' "$0"
	exit 2
	;;
esac
