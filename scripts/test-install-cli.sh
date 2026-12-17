#!/bin/bash
# Tests install-cli.sh on Linux: bash, zsh, fish and plain sh, each in a
# container as a user without sudo, against a Docktrine server on this machine.
#
#   scripts/test-install-cli.sh http://127.0.0.1:3000 <api key>
#
# The server has to serve the CLI (./build.sh cli). Use a throwaway one: it's
# logged in to from the containers, which are removed at the end.
set -euo pipefail
cd "$(dirname "$0")/.."

URL=${1:?usage: $0 <server url> <api key>}
KEY=${2:?usage: $0 <server url> <api key>}
IMAGE=docktrine-cli-install-test

docker build -q -t "$IMAGE" - >/dev/null <<'DOCKER'
FROM debian:trixie-slim
RUN apt-get update -qq && apt-get install -y -qq curl zsh fish python3 >/dev/null \
 && useradd -m -s /bin/bash tester
USER tester
WORKDIR /home/tester
DOCKER

docker run --rm -i --network host -e URL="$URL" -e KEY="$KEY" "$IMAGE" bash -s <<'TEST'
set -euo pipefail
fail() { echo "FAIL: $*"; exit 1; }
has() { grep -qF -- "$2" <<<"$1" || fail "expected \"$2\" in: $1"; }
hasnt() { ! grep -qF -- "$2" <<<"$1" || fail "didn't expect \"$2\" in: $1"; }
install() { curl -fsSL "$URL/cli.sh" | env "$@" sh 2>&1; }
blocks() { grep -c '^# >>> docktrine >>>$' "$1"; }
clean() { rm -rf /home/tester/.local /home/tester/.config /home/tester/.zshrc; cp /etc/skel/.bashrc /etc/skel/.profile /home/tester/; }

try() { # SHELL FILE COMMAND...: install twice, then use it in a new terminal
	local shell=$1 file=$2; shift 2
	clean
	[ "$shell" = zsh ] && printf 'alias x=y' >"$file" # no newline at the end
	out=$(install SHELL="/bin/$shell")
	has "$out" "to your PATH in $file"
	has "$out" "docktrine login $URL"
	[ "$(blocks "$file")" = 1 ] || fail "$shell: no block in $file"
	cp "$file" /tmp/once
	install SHELL="/bin/$shell" >/dev/null
	cmp "$file" /tmp/once || fail "$shell: the second run changed $file"
	out=$(env -i HOME="$HOME" TERM=dumb PATH=/usr/bin:/bin "$@" 2>/dev/null) || fail "$shell: not found in a new terminal"
	has "$out" "docktrine version"
	[ "$shell" != zsh ] || [ "$(head -1 "$file")" = "alias x=y" ] || fail "zsh: the first line changed"
	echo "ok   $shell"
}
try bash "$HOME/.bashrc" bash -ic 'docktrine --version'
try zsh "$HOME/.zshrc" zsh -ic 'docktrine --version'
try fish "$HOME/.config/fish/config.fish" fish -ic 'docktrine --version'
try sh "$HOME/.profile" sh -lc 'docktrine --version'

# The printed line works in this terminal
out=$(install SHELL=/bin/bash)
line=$(grep '^  export PATH=' <<<"$out")
(eval "$line"; docktrine --version >/dev/null) || fail "the line for this terminal"
fishline=$(install SHELL=/bin/fish | grep '^  set -gx')
fish -c "$fishline; docktrine --version" >/dev/null || fail "the line for this terminal in fish"
echo "ok   the line for this terminal"

# Another directory, with awkward characters, replaces the block in place
clean
install SHELL=/bin/bash >/dev/null
echo 'export AFTER=1' >>.bashrc
install SHELL=/bin/bash DOCKTRINE_INSTALL_DIR="$HOME/it's \$a dir" >/dev/null
[ "$(blocks .bashrc)" = 1 ] || fail "two blocks"
[ "$(tail -1 .bashrc)" = 'export AFTER=1' ] || fail "lines after the block moved"
out=$(env -i HOME="$HOME" TERM=dumb PATH=/usr/bin:/bin bash -ic 'command -v docktrine' 2>/dev/null)
[ "$out" = "$HOME/it's \$a dir/docktrine" ] || fail "other directory: $out"
install SHELL=/bin/fish DOCKTRINE_INSTALL_DIR="$HOME/it's \$a dir" >/dev/null
env -i HOME="$HOME" PATH=/usr/bin:/bin fish -ic 'docktrine --version' >/dev/null || fail "other directory in fish"
install SHELL=/bin/bash DOCKTRINE_INSTALL_DIR=relative >/dev/null
has "$(cat .bashrc)" "$HOME/relative"
echo "ok   another directory"

# A block without its end is left alone, and so is an unwritable file
clean
printf '# >>> docktrine >>>\nexport MINE=1\n' >.bashrc
out=$(install SHELL=/bin/bash)
has "$out" "Couldn't change"
has "$(cat .bashrc)" "export MINE=1"
clean; chmod 400 .bashrc
has "$(install SHELL=/bin/bash)" "Add this line to"
chmod 600 .bashrc
echo "ok   files it can't change"

clean
out=$(install SHELL=/bin/bash DOCKTRINE_NO_MODIFY_PATH=1)
cmp .bashrc /etc/skel/.bashrc || fail "DOCKTRINE_NO_MODIFY_PATH changed .bashrc"
has "$out" "Add this line to"
has "$(install SHELL=/usr/bin/nu)" "startup file"
echo "ok   DOCKTRINE_NO_MODIFY_PATH, and a shell it doesn't know"

# The login offer, on a real terminal while the script is piped in
cat >/tmp/login.py <<'PY'
import os, pty, select, signal, subprocess, sys, termios, time
url, key = os.environ["URL"], os.environ["KEY"]

def session(steps, **env):
    pid, fd = pty.fork()
    if pid == 0:
        os.environ.update(env)
        os.execvp("bash", ["bash", "-c", f"curl -fsSL {url}/cli.sh | sh"])
    out, steps, end = b"", list(steps), time.time() + 60
    while time.time() < end:
        if select.select([fd], [], [], 0.2)[0]:
            try:
                data = os.read(fd, 4096)
            except OSError:
                break
            if not data:
                break
            out += data
        if steps and steps[0][0].encode() in out:
            time.sleep(0.3)
            os.write(fd, steps.pop(0)[1].encode())
    echo = bool(termios.tcgetattr(fd)[3] & termios.ECHO) if not steps else None
    os.waitpid(pid, 0)
    return out.decode(), echo

def check(ok, what, out=""):
    if not ok:
        sys.exit(f"FAIL: {what}\n{out}")

out, _ = session([("[Y/n]", "n\n")])
check(f"  docktrine login {url}" in out, "after no, the command", out)
out, _ = session([], DOCKTRINE_NO_LOGIN="1")
check("[Y/n]" not in out and f"  docktrine login {url}" in out, "DOCKTRINE_NO_LOGIN", out)
out, echo = session([("[Y/n]", "\n"), ("won't show", "\x03")])
check("✓ The Docktrine CLI is ready" in out and echo, "Ctrl-C leaves the terminal as it was", out)
out, _ = session([("[Y/n]", "y\n"), ("won't show", "dkt_wrong\n")])
check("Nothing was saved" in out and f"  docktrine login {url}" in out, "a wrong key", out)
out, _ = session([("[Y/n]", "\n"), ("won't show", key + "\n")])
check("Logged in to" in out and key not in out, "logging in", out)
out, _ = session([])
check("You're logged in to" in out and "[Y/n]" not in out, "logged in already", out)
PY
clean
python3 /tmp/login.py
echo "ok   the login offer"
TEST

# BusyBox: its own sh, awk, wget and tail, and no curl
docker run --rm -i --network host -e URL="$URL" alpine:3.22 sh -s <<'TEST'
set -eu
adduser -D tester
su tester -c 'cd; for i in 1 2; do wget -qO- "$URL/cli.sh" | SHELL=/bin/ash sh >/dev/null; done
	[ "$(grep -c ">>> docktrine" .profile)" = 1 ] && env -i HOME="$HOME" PATH=/usr/bin:/bin sh -lc "docktrine --version" >/dev/null' ||
	{ echo "FAIL: Alpine"; exit 1; }
echo "ok   Alpine"
TEST
docker rmi "$IMAGE" >/dev/null
echo "All good"
