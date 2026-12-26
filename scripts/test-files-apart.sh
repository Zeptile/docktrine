#!/usr/bin/env bash
# Tests, in Docktrine's own image, that git clones and `docker compose
# config` run as a user that can't read data/, the SSH keys, the registries'
# logins or Docker's socket, and that private repositories still clone.
#
#   scripts/test-files-apart.sh            # builds docktrine:files-apart-test first
#   scripts/test-files-apart.sh IMAGE      # tests an image that already exists
#
# Runs TestFilesApart and TestPrivateRepository (internal/deploy) as root in
# a container of that image, with stand-ins for the files and the socket.
# This machine's own Docker socket isn't mounted.
set -euo pipefail
cd "$(dirname "$0")/.."

image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine:files-apart-test
	docker build -q -t "$image" .
fi
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# Static, since the image has musl
CGO_ENABLED=1 go test -c -tags osusergo,netgo,sqlite_omit_load_extension \
	-ldflags '-linkmode external -extldflags -static' -o "$tmp/deploy.test" ./internal/deploy
# As people mount it: the directory open, the key not
mkdir -m 755 "$tmp/ssh"
echo private >"$tmp/ssh/id_ed25519"
chmod 600 "$tmp/ssh/id_ed25519"

# The image leaves out git's server, which the tests clone from
# With the limits of deploy/docker-compose.yml
limits=(--cap-drop ALL --security-opt no-new-privileges --pids-limit 4096)
for c in CHOWN DAC_OVERRIDE FOWNER KILL SETGID SETUID; do limits+=(--cap-add $c); done
docker run --rm "${limits[@]}" -e DOCKTRINE_APART_TEST=1 -v "$tmp/deploy.test:/deploy.test:ro" -v "$tmp/ssh:/ssh:ro" \
	--entrypoint sh "$image" -c 'apk add -q --no-cache git-daemon >/dev/null &&
		exec /deploy.test -test.v -test.run "^(TestFilesApart|TestPrivateRepository)$"'
