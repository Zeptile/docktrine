#!/usr/bin/env bash
# Smoke test for the docktrine-dbtools image. Needs Docker, and touches
# nothing but the containers and the volume it creates (dbtools-smoke-*).
#
#   dbtools/smoke-test.sh            # builds docktrine-dbtools:smoke first
#   dbtools/smoke-test.sh IMAGE      # tests an image that already exists
#
# It checks that:
#   - the tools land in a volume, and installing them again changes nothing
#   - they run in the official images, Debian and Alpine
#   - a snapshot with its log restores, in an image that has nothing else
set -euo pipefail

image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine-dbtools:smoke
	docker build -q -t "$image" "$(dirname "$0")" >/dev/null
fi
postgres="${POSTGRES_IMAGE:-postgres:18.7-trixie}"
alpine="${POSTGRES_ALPINE_IMAGE:-postgres:17-alpine}"
volume=dbtools-smoke
trap 'docker volume rm -f "$volume" >/dev/null' EXIT
docker volume create "$volume" >/dev/null

in_volume() { docker run --rm --network none -v "$volume:/opt/docktrine:ro" --entrypoint sh "$@"; }

docker run --rm --network none -v "$volume:/opt/docktrine" "$image"
before="$(in_volume "$postgres" -c 'ls -i /opt/docktrine/pgbackrest')"
docker run --rm --network none -v "$volume:/opt/docktrine" "$image"
[ "$before" = "$(in_volume "$postgres" -c 'ls -i /opt/docktrine/pgbackrest')" ] || { echo "installed again, though nothing changed" >&2; exit 1; }
[ "$(in_volume "$postgres" -c 'ls -A /opt/docktrine | xargs')" = "ca-certificates.crt pgbackrest" ] || { echo "it leaves more than the tools" >&2; exit 1; }
in_volume "$postgres" -c 'grep -q "BEGIN CERTIFICATE" /opt/docktrine/ca-certificates.crt' || { echo "no public certificate authorities" >&2; exit 1; }
echo "ok installed once"

in_volume "$alpine" -c '/opt/docktrine/pgbackrest version'
echo "ok runs on Alpine"

in_volume --user postgres "$postgres" -euc '
cd /tmp; export PATH="$(ls -d /usr/lib/postgresql/*/bin):$PATH"
t="/opt/docktrine/pgbackrest --config=/tmp/c --stanza=s"
printf "[global]\nrepo1-path=/tmp/repo\nrepo1-retention-full=1\nrepo1-bundle=y\nrepo1-block=y\ncompress-type=zst\narchive-async=y\nspool-path=/tmp/spool\nlock-path=/tmp/lock\nlog-level-file=off\n[s]\npg1-path=/tmp/a\npg1-socket-path=/tmp\n" >c
initdb -D a --auth=trust >/dev/null
printf "archive_mode=on\narchive_command='\''%s archive-push %%p'\''\nunix_socket_directories='\''/tmp'\''\n" "$t" >>a/postgresql.conf
pg_ctl -D a -s -w -l a.log start || { cat a.log; exit 1; }
$t stanza-create
$t --type=full backup
psql -h /tmp -qc "CREATE TABLE x AS SELECT generate_series(1, 1000) i"
pg_ctl -D a -s -w stop
$t --pg1-path=/tmp/b restore
pg_ctl -D b -s -w -l b.log start || { cat b.log; exit 1; }
# It answers while it still reads the log, before the table is there
for _ in $(seq 60); do [ "$(psql -h /tmp -XAtc "SELECT pg_is_in_recovery()")" = f ] && break; sleep 1; done
[ "$(psql -h /tmp -XAtc "SELECT sum(i) FROM x")" = 500500 ] || { cat b.log; exit 1; }'
echo "ok a snapshot and its log restore"
