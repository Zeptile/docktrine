#!/bin/bash
# Tests both CLI installers on Windows, run from Git Bash:
#
#   scripts/test-install-cli-windows.sh <server url> <api key> <cli dir>
#
# The server serves <cli dir>. This changes the user's PATH and saved login, so
# it's for CI, not for a machine someone uses.
set -euo pipefail
URL=$1 KEY=$2 CLI=$3
DIR="$(cygpath -u "$LOCALAPPDATA")/Programs/docktrine"
WINDIR_=$(cygpath -w "$DIR")
TMP=$(mktemp -d)
here=$(cd "$(dirname "$0")" && pwd)

fail() { echo "FAIL: $*"; exit 1; }
has() { grep -qF -- "$2" <<<"$1" || fail "expected \"$2\" in: $1"; }
ps() { MSYS_NO_PATHCONV=1 powershell.exe -NoProfile -Command "$1" </dev/null | tr -d '\r'; }
# Git Bash's timeout doesn't stop Windows programs, so a hang would last until
# the job ends. This shows how far it came, in $TMP/out, and gives up
bounded() {
	MSYS_NO_PATHCONV=1 "$@" </dev/null >"$TMP/out" 2>&1 &
	local pid=$!
	for _ in $(seq 120); do
		kill -0 $pid 2>/dev/null || { wait $pid; return; }
		sleep 1
	done
	echo "timed out: $*"
	ps 'Get-CimInstance Win32_Process | Where-Object { $_.Name -match "powershell|pwsh|docktrine" } | ForEach-Object { "$($_.ProcessId) $($_.ParentProcessId) $($_.CommandLine)" }'
	taskkill //f //t //im "$(basename "$1")" >/dev/null 2>&1 || true
	return 1
}
user_path() { ps '(Get-Item HKCU:\Environment).GetValue("Path", "", "DoNotExpandEnvironmentNames")'; }
times_on_path() { user_path | tr ';' '\n' | grep -cixF -- "$WINDIR_" || true; }
# The PATH a new window gets
new_path() { cygpath -u -p "$(ps '[Environment]::GetEnvironmentVariable("Path","Machine") + ";" + [Environment]::GetEnvironmentVariable("Path","User")' | sed 's/;;*$//')"; }

echo "uname: $(uname -s) $(uname -m); processor: ${PROCESSOR_IDENTIFIER:-}"
ps '[Microsoft.Win32.Registry]::CurrentUser.OpenSubKey("Environment", $true).SetValue("Path", "%USERPROFILE%\keepme", "ExpandString")'

# ---- Git Bash
out=$(curl -fsSL "$URL/cli.sh" | sh 2>&1) || fail "cli.sh: $out"
echo "$out"
has "$out" "to your Windows user PATH"
has "$out" "docktrine login $URL"
[ "$(times_on_path)" = 1 ] || fail "PATH: $(user_path)"
has "$(user_path)" '%USERPROFILE%\keepme'
line=$(grep '^  export PATH=' <<<"$out") || fail "no line for this window"
(eval "$line"; docktrine --version) || fail "the line for this window"
curl -fsSL "$URL/cli.sh" | sh >/dev/null 2>&1
[ "$(times_on_path)" = 1 ] || fail "twice on PATH: $(user_path)"
PATH="$(new_path):/usr/bin" bash -c 'docktrine --version' || fail "a new Git Bash"
echo "ok   cli.sh in Git Bash"

# ---- the same install from PowerShell, 5.1 and 7
for shell in powershell.exe pwsh.exe; do
	command -v "$shell" >/dev/null || continue
	bounded "$shell" -NoProfile -NonInteractive -Command "irm $URL/cli.ps1 | iex; docktrine --version" || fail "$shell: $(cat "$TMP/out")"
	out=$(cat "$TMP/out")
	has "$out" "Installed docktrine"
	has "$out" "$WINDIR_"
	has "$out" "docktrine login $URL"
	has "$out" "docktrine version"
	[ "$(times_on_path)" = 1 ] || fail "$shell: PATH $(user_path)"
	echo "ok   cli.ps1 in $shell"
done
# And cli.ps1's own PATH entry
ps '[Microsoft.Win32.Registry]::CurrentUser.OpenSubKey("Environment", $true).SetValue("Path", "%USERPROFILE%\keepme", "ExpandString")'
ps "\$env:DOCKTRINE_NO_MODIFY_PATH=1; irm $URL/cli.ps1 | iex" >/dev/null
[ "$(times_on_path)" = 0 ] || fail "DOCKTRINE_NO_MODIFY_PATH in PowerShell"
curl -fsSL "$URL/cli.sh" | DOCKTRINE_NO_MODIFY_PATH=1 sh >/dev/null 2>&1
[ "$(times_on_path)" = 0 ] || fail "DOCKTRINE_NO_MODIFY_PATH in Git Bash"
ps "irm $URL/cli.ps1 | iex" >/dev/null
[ "$(times_on_path)" = 1 ] || fail "cli.ps1's PATH entry: $(user_path)"
has "$(user_path)" '%USERPROFILE%\keepme'
PATH="$(new_path)" cmd.exe //d //c "docktrine --version" || fail "cmd"
echo "ok   one install, one PATH entry"

export PATH="$PATH:$DIR"
machine=$(ps '(Get-CimInstance Win32_Processor | Select-Object -First 1).Architecture')
want=$([ "$machine" = 12 ] && echo arm64 || echo amd64)
cmp "$DIR/docktrine.exe" "$CLI/docktrine-windows-$want.exe" || fail "not the $want build"
echo "ok   the $want build"

# ---- using it
printf '%s' "$KEY" | docktrine login "$URL" --key-stdin
docktrine whoami
ps 'docktrine whoami' | grep -q "$URL" || fail "the login in PowerShell"
has "$(curl -fsSL "$URL/cli.sh" | sh 2>&1)" "You're logged in to"
has "$(ps "irm $URL/cli.ps1 | iex")" "You're logged in to"
echo "ok   one login"

# ---- arguments Git Bash rewrites
python "$here/test-cli-server.py" "$TMP/seen" "$TMP/port" &
fake=$!
trap 'kill $fake 2>/dev/null || true' EXIT
for _ in $(seq 50); do [ -s "$TMP/port" ] && break; sleep 0.2; done
FAKE="http://127.0.0.1:$(cat "$TMP/port")"
sent() { : >"$TMP/seen"; docktrine --api-url "$FAKE" --api-key dkt_x "$@" >"$TMP/out" 2>&1 || true; cat "$TMP/seen"; }
body=$(sent routes add --host a.example.com --backend 10.0.0.1:80 --health /healthz --path /api --path=/v2/x --allow fd00::/8 --deny 10.0.0.0/8 --deny ::/0)
echo "routes add sent: $body"; cat "$TMP/out"
for part in '"/healthz"' '"/api"' '"/v2/x"' '"fd00::/8"' '"10.0.0.0/8"' '"::/0"'; do has "$body" "$part"; done
body=$(sent secrets set prod --app shop A=/abc+d/e== B=/ C=postgres://u:p@db/x)
echo "secrets set sent: $body"; cat "$TMP/out"
for part in '"A":"/abc+d/e=="' '"B":"/"' '"C":"postgres://u:p@db/x"'; do has "$body" "$part"; done
for value in /c/data /bin/sh /a:/b vol:/data /tmp/x; do
	body=$(sent secrets set prod --app shop "A=$value")
	if [ -n "$body" ]; then
		has "$body" "\"A\":\"$value\""
	else
		has "$(cat "$TMP/out")" "MSYS_NO_PATHCONV=1"
		echo "     refused A=$value"
	fi
	body=$(MSYS_NO_PATHCONV=1 sent secrets set prod --app shop "A=$value")
	has "$body" "\"A\":\"$value\""
done
echo "ok   arguments"

# ---- Git Bash's window, mintty, where programs get a pipe for a terminal
if [ -x /c/msys64/usr/bin/bash ]; then
	MSYSTEM=MSYS timeout 300 /c/msys64/usr/bin/bash -lc 'command -v expect >/dev/null || pacman -S --noconfirm --needed expect >/dev/null'
	docktrine logout --all >/dev/null
	MSYS=disable_pcon MSYSTEM=MSYS /c/msys64/usr/bin/bash -lc \
		"expect '$here/test-cli-mintty.exp' '$(cygpath -m "$DIR/docktrine.exe")' '$URL' '$KEY' '$FAKE'" || fail "mintty"
	docktrine whoami >/dev/null || fail "the login made in mintty"
	echo "ok   mintty"
fi

# ---- updating while one runs, twice, since the first leaves one running
docktrine --api-url "$FAKE" --api-key dkt_x logs prod --app shop -f >"$TMP/follow" &
sleep 2
has "$(cat "$TMP/follow")" "line"
docktrine update --force || fail "update"
docktrine update --force || fail "a second update"
curl -fsSL "$URL/cli.sh" | sh >/dev/null || fail "cli.sh over a running one"
ps "irm $URL/cli.ps1 | iex" | grep -q "Installed docktrine" || fail "cli.ps1 over a running one"
ps 'Get-Process docktrine | Stop-Process -Force'
sleep 1
docktrine --version >/dev/null
[ "$(ls "$DIR")" = docktrine.exe ] || fail "left behind: $(ls "$DIR")"
echo "ok   updating a running .exe"
echo "All good"
