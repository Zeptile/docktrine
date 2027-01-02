#!/usr/bin/env bash
# Backs up and restores volumes of this machine's Docker, with destinations
# that fail and lie: TestBackupCopies in internal/deploy. It runs in a
# container, so that the containers of the test can connect to it whatever the
# firewall says. What it makes is removed at the end.
#
#   backups.sh                      # all, side by side
#   backups.sh damaged restart      # some
#
#   AGENT=image    # of wg/Dockerfile; built when it isn't given
set -euo pipefail
here="$(cd "$(dirname "$0")/../.." && pwd)"
work="$(mktemp -d)" mark="docktrine-copies"
agent="${AGENT:-}"
clean() {
	# By name only: other helpers may be someone else's
	docker ps -aq --filter "name=^${mark}-run-" | xargs -r docker rm -fv >/dev/null
	docker ps -aq --filter "name=^dktcopies-" | xargs -r docker rm -fv >/dev/null
	docker volume ls -q | grep -E "^(dktcopies-|$mark-[0-9a-z-]+\$)" | xargs -r docker volume rm >/dev/null || true
	rm -rf "$work"
}
trap clean EXIT
if [ -z "$agent" ]; then
	agent=docktrine-wg:backups-test
	docker build -q -f "$here/wg/Dockerfile" -t "$agent" "$here" >/dev/null &
fi
# cgo, for SQLite: static, so that it runs anywhere
(cd "$here/internal/deploy" && go test -c -tags osusergo,netgo -ldflags '-extldflags "-static"' -o "$work/deploy.test" . 2>"$work/build.log") ||
	{ cat "$work/build.log"; exit 1; }
wait

tests=("$@")
[ $# -gt 0 ] || tests=(node-and-elsewhere only-elsewhere through-docktrine breaks no-room damaged restart deleting every-day)
declare -A running
for t in "${tests[@]}"; do
	# shellcheck disable=SC2016
	docker run --rm --name "$mark-run-$t" -v /var/run/docker.sock:/var/run/docker.sock -v "$work/deploy.test:/t:ro" --tmpfs /tmp \
		-e DOCKTRINE_BACKUPS_TEST="$agent" -e NAME="$mark-$t" -e T="$t" --entrypoint sh alpine:3.25 -c \
		'DOCKTRINE_BACKUPS_TEST_IP=$(hostname -i) exec /t -test.v -test.timeout 100s -test.run "^TestBackupCopies\$/^all\$/^$T\$"' \
		>"$work/$t.log" 2>&1 & running[$t]=$!
done
failed=0
for t in "${tests[@]}"; do
	if wait "${running[$t]}" && grep -q -- "--- PASS: TestBackupCopies/all/$t " "$work/$t.log"; then
		grep -- "--- PASS: TestBackupCopies/all/$t " "$work/$t.log"
	else
		failed=1
		echo "== $t FAILED"
		tail -60 "$work/$t.log"
	fi
done
exit $failed
