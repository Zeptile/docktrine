#!/usr/bin/env bash
# Tests the checks of nodes and the gateway on two real ones: one set up
# badly, and one set up well that then gets a kernel update and other SSH
# settings. Takes about a minute.
#
#   scripts/test-node-checks.sh            # builds docktrine:checks-test first
#   scripts/test-node-checks.sh IMAGE      # tests an image that already exists
#
# Both are throwaway nodes, Docker in a container (docker:dind), that this
# script starts and removes. It touches nothing else on this machine. NODE is
# what their names begin with.
set -euo pipefail
cd "$(dirname "$0")/.."

node="${NODE:-docktrine-checks-test}"
image="${1:-}"
if [ -z "$image" ]; then
	image=docktrine:checks-test
	docker build -q -t "$image" .
fi
helper="$(sed -n 's/^const helperImage = "\(.*\)"$/\1/p' internal/deploy/stack.go)"
tmp="$(mktemp -d)"
trap 'docker rm -fv "$node-bad" "$node-good" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT

waitFor() { # WHAT COMMAND...
	local what="$1"
	shift
	for _ in $(seq 240); do
		"$@" >/dev/null 2>&1 && return
		sleep 0.25
	done
	echo "FAIL  $what doesn't come up" >&2
	exit 1
}
docker save -o "$tmp/image.tar" "$image"

on() { docker exec -i "$node-$1" "${@:2}"; }
start() { # bad|good "DOCKERD ARGS" "DOCKTRINE ARGS"
	docker run -d --privileged --name "$node-$1" -e DOCKER_TLS_CERTDIR= docker:dind $2 >/dev/null
	waitFor "$1's Docker" on "$1" docker version
	docker exec -i "$node-$1" docker load -q <"$tmp/image.tar" >/dev/null
	on "$1" docker run -d --name docktrine $3 -v /data:/app/data -v /var/run/docker.sock:/var/run/docker.sock "$image" >/dev/null
	waitFor "$1's Docktrine" on "$1" wget -qO- http://127.0.0.1:3000/healthz
	on "$1" docker pull -q "$helper" >/dev/null
	on "$1" docker exec docktrine cat data/initial-api-key >"$tmp/$1.key"
}
get() { # bad|good PATH: from the node itself, as the good one's port is closed to others
	on "$1" wget -qO- --header "X-API-Key: $(cat "$tmp/$1.key")" "http://127.0.0.1:3000/api$2"
}

failed=0
want() { # bad|good WHAT CHECK=STATUS...
	local out got c
	out="$(get "$1" /nodes/local/checks)"
	for c in "${@:3}"; do
		got="$(jq -r --arg id "${c%%=*}" '.checks[] | select(.id == $id) | .status' <<<"$out")"
		if [ "$got" = "${c#*=}" ]; then echo "ok    $2: $c"; else
			echo "FAIL  $2: ${c%%=*} is \"$got\", want ${c#*=}: $(jq -c --arg id "${c%%=*}" '.checks[] | select(.id == $id)' <<<"$out")" >&2
			failed=1
		fi
	done
}
same() { # WHAT GOT WANT
	if [ "$2" = "$3" ]; then echo "ok    $1: $2"; else
		echo "FAIL  $1: $2, want $3" >&2
		failed=1
	fi
}

limits="--cap-drop ALL --security-opt no-new-privileges --pids-limit 4096"
for c in CHOWN DAC_OVERRIDE FOWNER KILL SETGID SETUID; do limits+=" --cap-add $c"; done
key="$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
start bad "--seccomp-profile=unconfined" "-p 3000:3000" &
bad=$!
# By its socket only
start good "dockerd --host=unix:///var/run/docker.sock" "-p 127.0.0.1:3000:3000 -e DOCKTRINE_SECRET_KEY=$key $limits" &
wait $!
wait $bad
# The bad one
on bad docker run -d --name other "$helper" sleep 1000 >/dev/null
want bad "set up badly" docker-api=failed seccomp=failed docktrine-port=failed own-limits=warning secrets-key=warning \
	beside=warning host-ports=warning ssh=unknown
same "its alerts" "$(get bad /alerts | jq -r '[.[] | select(.kind == "node-security") | select(.subject | test("docker-api|seccomp|docktrine-port")) | .severity + " " + .subject] | sort | join(", ")')" \
	"critical local docker-api, warning local docktrine-port, warning local seccomp"

cli="$(on bad docker exec docktrine sh -c 'ls /app/cli/docktrine-linux-'"$(docker version -f '{{.Server.Arch}}')")"
out="$(on bad docker exec -e DOCKTRINE_API_URL=http://127.0.0.1:3000 -e DOCKTRINE_API_KEY="$(cat "$tmp/bad.key")" docktrine "$cli" nodes checks --gateway)"
echo "$out"
same "the CLI has the worst first" "$(sed -n '2s/^ *\([a-z]*\) .*/\1/p' <<<"$out")" failed

# The good one
kernel="$(uname -r)"
on good sh -c "rm -rf /lib/modules; mkdir -p /etc/ssh/sshd_config.d /lib/modules/$kernel
	touch /lib/modules/$kernel/modules.dep
	printf 'Include /etc/ssh/sshd_config.d/*.conf\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nUsePAM yes\n' >/etc/ssh/sshd_config
	chmod 600 /etc/ssh/sshd_config"
want good "set up well" docker-api=ok seccomp=ok docktrine-port=ok own-limits=ok secrets-key=ok beside=ok ssh=ok reboot=ok
out="$(get good /gateway/checks)"
same "it's the gateway too" "$(jq -r '"\(.node) \(.gateway)"' <<<"$out")" "local true"
for c in docker:"$(on good docker version -f '{{.Server.Version}}')" runc:"$(on good runc --version | sed -n 's/^runc version //p')"; do
	same "the version of ${c%%:*} is read" "$(jq -r --arg id "${c%%:*}" --arg v "${c#*:}" '.checks[] | select(.id == $id) | .title | contains($v)' <<<"$out")" true
done
same "nothing was made on the node" "$(on good sh -c 'ls -d /sys/fs/selinux/enforce /run/reboot-required 2>/dev/null' || true)" ""
same "nor left" "$(on good docker ps -aq --filter label=docktrine.role=helper | wc -l)" 0

on good sh -c "mkdir -p /lib/modules/999.$kernel; touch /lib/modules/999.$kernel/modules.dep
	echo 'PasswordAuthentication yes' >/etc/ssh/sshd_config.d/50-cloud-init.conf"
want good "after an update" reboot=warning ssh=warning
on good sh -c "rm -r /lib/modules/999.$kernel; touch /run/reboot-required; ln -sf /nowhere /etc/ssh/sshd_config.d/50-cloud-init.conf"
want good "with a file that can't be read" reboot=warning ssh=unknown

[ "$failed" = 0 ] && echo "All good"
exit "$failed"
