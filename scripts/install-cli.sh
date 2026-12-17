#!/bin/sh
#
# Docktrine CLI installer
#
# Installs the docktrine command from your Docktrine server, the same
# version as the server, for macOS, Linux, or Git Bash on Windows
# (PowerShell has cli.ps1, which installs to the same place):
#
#   curl -fsSL https://docktrine.example.com/cli.sh | sh
#
# It goes in /usr/local/bin (with sudo if needed), or ~/.local/bin when
# there's no sudo; on Windows, in %LOCALAPPDATA%\Programs\docktrine. When
# that isn't on your PATH, it's added to your shell's startup file (or to
# your Windows user PATH). Then it offers to log in to the server.
#
# Set these on the sh side of the pipe, e.g. `| DOCKTRINE_INSTALL_DIR=~/bin sh`:
#
#   DOCKTRINE_INSTALL_DIR=DIR     install there
#   DOCKTRINE_NO_MODIFY_PATH=1    don't change your PATH, only say how
#   DOCKTRINE_NO_LOGIN=1          don't offer to log in
#
# Run it again any time to reinstall; `docktrine update` does the same.

# Filled in when Docktrine serves this script
DOCKTRINE_URL=""

# Everything runs from main, at the end of the file, so a download cut
# short never runs half a script.

# ---------------------------------------------------------------- output

setup_colors() {
	if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != "dumb" ]; then
		esc=$(printf '\033')
		BOLD="$esc[1m" DIM="$esc[2m" RED="$esc[31m" GREEN="$esc[32m"
		YELLOW="$esc[33m" CYAN="$esc[36m" RESET="$esc[0m"
	else
		BOLD="" DIM="" RED="" GREEN="" YELLOW="" CYAN="" RESET=""
	fi
}

step() { printf '%s›%s %s\n' "$CYAN" "$RESET" "$*"; }
ok() { printf '%s✓%s %s\n' "$GREEN" "$RESET" "$*"; }
warn() { printf '%s!%s %s\n' "$YELLOW" "$RESET" "$*"; }
info() { printf '  %s%s%s\n' "$DIM" "$*" "$RESET"; }

die() {
	printf '\n%s✗ %s%s\n' "$RED$BOLD" "$1" "$RESET" >&2
	shift
	for line in "$@"; do
		printf '  %s\n' "$line" >&2
	done
	printf '\n' >&2
	exit 1
}

# ---------------------------------------------------------------- checks

check_url() {
	DOCKTRINE_URL="${DOCKTRINE_URL:-${DOCKTRINE_API_URL:-}}"
	DOCKTRINE_URL="${DOCKTRINE_URL%/}"
	[ -n "$DOCKTRINE_URL" ] && return 0
	die "This script doesn't know where your Docktrine server is." \
		"Run it with the address set, e.g.:" \
		"  curl -fsSL https://docktrine.example.com/cli.sh | DOCKTRINE_API_URL=https://docktrine.example.com sh"
}

detect_platform() {
	os=$(uname -s)
	EXE=""
	case "$os" in
	Linux) OS=linux ;;
	Darwin) OS=darwin ;;
	MINGW* | MSYS* | CYGWIN*) OS=windows EXE=.exe ;;
	*) die "The Docktrine CLI runs on macOS, Linux and Windows, not $os." ;;
	esac

	arch=$(uname -m)
	case "$arch" in
	x86_64 | amd64) ARCH=amd64 ;;
	aarch64 | arm64) ARCH=arm64 ;;
	*) die "There's no Docktrine CLI for $arch processors." \
		"There are builds for x86-64 (amd64) and ARM64." ;;
	esac

	# A Terminal running under Rosetta reports x86_64 on Apple silicon:
	# the native build is faster
	if [ "$OS" = darwin ] && [ "$ARCH" = amd64 ] &&
		[ "$(sysctl -n sysctl.proc_translated 2>/dev/null)" = 1 ]; then
		ARCH=arm64
	fi
	# Git Bash is often an x64 program, emulated on ARM64 Windows, and uname
	# then says x86_64. The kernel's name or the processor's gives it away
	if [ "$OS" = windows ]; then
		case "$os ${PROCESSOR_ARCHITEW6432:-} ${PROCESSOR_IDENTIFIER:-}" in
		*ARM64* | *ARMv8* | *ARMv9*) ARCH=arm64 ;;
		esac
	fi
}

# fetch URL FILE: downloads URL into FILE
fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL -A "docktrine-cli-installer" --connect-timeout 15 -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -U "docktrine-cli-installer" -T 15 -O "$2" "$1"
	else
		die "Installing needs curl or wget, and neither is here."
	fi
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | cut -d' ' -f1
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$1" | sed 's/.* //'
	fi
}

# ---------------------------------------------------------------- install

download() {
	NAME="docktrine-$OS-$ARCH$EXE"
	BIN="docktrine$EXE"
	TMP_DIR=$(mktemp -d 2>/dev/null || mktemp -d -t docktrine)
	trap 'rm -rf "$TMP_DIR"' EXIT
	trap 'exit 130' INT TERM

	step "Downloading the CLI for $OS/$ARCH from $DOCKTRINE_URL"
	if ! fetch "$DOCKTRINE_URL/cli/$NAME" "$TMP_DIR/$BIN"; then
		die "Couldn't download $DOCKTRINE_URL/cli/$NAME" \
			"Check that the address is right and that this machine can reach it:" \
			"  curl -I $DOCKTRINE_URL/cli/$NAME"
	fi

	if ! fetch "$DOCKTRINE_URL/cli/checksums.txt" "$TMP_DIR/checksums.txt"; then
		die "Couldn't download the checksums from $DOCKTRINE_URL/cli/checksums.txt"
	fi
	want=$(grep " $NAME\$" "$TMP_DIR/checksums.txt" | cut -d' ' -f1)
	got=$(sha256_of "$TMP_DIR/$BIN")
	if [ -z "$got" ]; then
		warn "No sha256sum, shasum or openssl here: skipping the checksum check"
	elif [ -z "$want" ] || [ "$want" != "$got" ]; then
		die "The download is damaged: its checksum doesn't match the server's." \
			"Run the command again. If it keeps happening, something between" \
			"here and $DOCKTRINE_URL is changing the file."
	else
		ok "Checksum verified"
	fi

	chmod 755 "$TMP_DIR/$BIN"
	if ! VERSION=$("$TMP_DIR/$BIN" --version 2>/dev/null); then
		die "The downloaded CLI doesn't run on this machine ($OS/$ARCH)."
	fi
	# "docktrine version v0.4.0" -> "v0.4.0"
	VERSION=${VERSION##* version }
}

# choose_dir sets DIR, and SUDO when writing there needs it
choose_dir() {
	SUDO=""
	if [ -n "${DOCKTRINE_INSTALL_DIR:-}" ]; then
		DIR="$DOCKTRINE_INSTALL_DIR"
		[ "$OS" = windows ] && DIR=$(cygpath -u "$DIR")
		# PATH needs it absolute
		case "$DIR" in
		/*) ;;
		*) DIR="$(pwd)/$DIR" ;;
		esac
		[ "$DIR" = / ] || DIR="${DIR%/}"
		mkdir -p "$DIR" 2>/dev/null || true
		[ -w "$DIR" ] && return 0
		command -v sudo >/dev/null 2>&1 && SUDO=sudo && return 0
		die "Can't write to $DIR." "Choose another DOCKTRINE_INSTALL_DIR, or run as a user that can."
	fi

	if [ "$OS" = windows ]; then
		# Where cli.ps1 installs too
		[ -n "${LOCALAPPDATA:-}" ] || die "LOCALAPPDATA isn't set, so there's no telling where to install." \
			"Choose a directory with DOCKTRINE_INSTALL_DIR."
		DIR="$(cygpath -u "$LOCALAPPDATA")/Programs/docktrine"
		mkdir -p "$DIR" || die "Couldn't create $DIR."
		return 0
	fi

	DIR=/usr/local/bin
	if [ -d "$DIR" ] && [ -w "$DIR" ]; then
		return 0
	fi
	if [ "$(id -u)" = 0 ]; then
		mkdir -p "$DIR" && return 0
	elif command -v sudo >/dev/null 2>&1; then
		SUDO=sudo
		return 0
	fi
	DIR="$HOME/.local/bin"
	mkdir -p "$DIR" || die "Couldn't create $DIR."
}

install_binary() {
	if [ -n "$SUDO" ]; then
		step "Installing to $DIR (sudo asks for your password)"
		# Piped into sh, stdin is the script: sudo asks on the terminal
		$SUDO mkdir -p "$DIR" || die "Couldn't create $DIR with sudo." \
			"Install somewhere you can write instead:" \
			"  curl -fsSL $DOCKTRINE_URL/cli.sh | DOCKTRINE_INSTALL_DIR=~/.local/bin sh"
	else
		step "Installing to $DIR"
	fi
	if [ "$OS" = windows ]; then
		install_windows
		ok "Installed docktrine $VERSION to $DIR/$BIN"
		return 0
	fi
	# Copy next to the old binary, then rename over it: a running docktrine
	# keeps working, and nothing ever sees half a file
	$SUDO cp "$TMP_DIR/$BIN" "$DIR/.docktrine.new" &&
		$SUDO chmod 755 "$DIR/.docktrine.new" &&
		$SUDO mv -f "$DIR/.docktrine.new" "$DIR/docktrine" ||
		die "Couldn't install to $DIR." \
			"Install somewhere you can write instead:" \
			"  curl -fsSL $DOCKTRINE_URL/cli.sh | DOCKTRINE_INSTALL_DIR=~/.local/bin sh"
	ok "Installed docktrine $VERSION to $DIR/docktrine"
}

# Windows won't replace a running .exe, but will rename it: move the old one
# aside, then the new one in. What can't be deleted yet, the CLI cleans up
# later.
install_windows() {
	exe="${DIR:?}/${BIN:?}"
	old="$exe.old"
	rm -f "${old:?}" 2>/dev/null || true
	# Still running since an earlier update
	[ -e "$old" ] && old="$old-$$"
	if cp "$TMP_DIR/$BIN" "$exe.new" &&
		{ [ ! -e "$exe" ] || mv -f "$exe" "$old"; }; then
		if mv -f "$exe.new" "$exe"; then
			rm -f "${old:?}" 2>/dev/null || true
			return 0
		fi
		[ -e "$old" ] && mv -f "$old" "$exe"
	fi
	rm -f "${exe:?}.new"
	die "Couldn't install to $DIR." \
		"Install somewhere you can write instead:" \
		"  curl -fsSL $DOCKTRINE_URL/cli.sh | DOCKTRINE_INSTALL_DIR=~/bin sh"
}

# ---------------------------------------------------------------- PATH

MARK_START="# >>> docktrine >>>"
MARK_END="# <<< docktrine <<<"

# quoted STRING: in single quotes, for sh, bash and zsh
quoted() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }

# fish_quoted STRING: in single quotes, for fish
fish_quoted() { printf "'%s'" "$(printf '%s' "$1" | sed "s/[\\\\']/\\\\&/g")"; }

# shell_file sets FILE, the startup file new terminals read, and LINE, what
# puts DIR on the PATH in it. It fails for a shell it doesn't know.
shell_file() {
	shell="${SHELL:-}"
	if [ -z "$shell" ] && command -v getent >/dev/null 2>&1; then
		shell=$(getent passwd "$(id -u)" | cut -d: -f7) || shell=""
	fi
	q=$(quoted "$DIR")
	LINE="case \":\$PATH:\" in *:$q:*) ;; *) export PATH=$q:\"\$PATH\" ;; esac"
	NOW="export PATH=$q:\"\$PATH\""
	case "${shell##*/}" in
	zsh) FILE="${ZDOTDIR:-$HOME}/.zshrc" ;;
	bash)
		FILE="$HOME/.bashrc"
		# Terminals on macOS start login shells, which read only the first
		# of these that exists
		if [ "$OS" = darwin ]; then
			FILE="$HOME/.bash_profile"
			for f in .bash_profile .bash_login .profile; do
				[ -e "$HOME/$f" ] && FILE="$HOME/$f" && break
			done
		fi
		;;
	fish)
		FILE="${XDG_CONFIG_HOME:-$HOME/.config}/fish/config.fish"
		q=$(fish_quoted "$DIR")
		LINE="contains -- $q \$PATH; or set -gx PATH $q \$PATH"
		NOW="set -gx PATH $q \$PATH"
		;;
	sh | dash | ash | ksh | mksh | "") FILE="$HOME/.profile" ;;
	*) return 1 ;;
	esac
}

# write_block puts the PATH lines in FILE, once, between markers. A block
# from an earlier install is replaced where it is.
write_block() {
	BLOCK="$MARK_START
# Added by the Docktrine CLI installer
$LINE
$MARK_END"
	if [ -e "$FILE" ] && grep -qxF "$MARK_START" "$FILE"; then
		# Without its end, there's no telling what's ours
		grep -qxF "$MARK_END" "$FILE" || return 1
		BLOCK="$BLOCK" START="$MARK_START" END="$MARK_END" awk '
			$0 == ENVIRON["START"] { if (!done) print ENVIRON["BLOCK"]; done = skip = 1 }
			!skip { print }
			$0 == ENVIRON["END"] { skip = 0 }' "$FILE" >"$TMP_DIR/rc" || return 1
		cmp -s "$TMP_DIR/rc" "$FILE" && return 0
		# Written in place: it may be a link into someone's dotfiles
		[ -w "$FILE" ] && cat "$TMP_DIR/rc" >"$FILE"
		return
	fi
	mkdir -p "$(dirname "$FILE")" 2>/dev/null || return 1
	if [ -s "$FILE" ]; then
		[ -w "$FILE" ] || return 1
		# Not onto the end of a last line that has no newline
		[ -z "$(tail -c 1 "$FILE")" ] || printf '\n' >>"$FILE" || return 1
		printf '\n' >>"$FILE" || return 1
	fi
	(printf '%s\n' "$BLOCK" >>"$FILE") 2>/dev/null
}

# windows_path adds DIR to the user's PATH in the registry, as cli.ps1 does.
# It reads the entries unexpanded, so ones like %USERPROFILE%\bin stay as
# they are. Prints "added" or "there".
windows_path() {
	# shellcheck disable=SC2016 # PowerShell's variables, not ours
	MSYS_NO_PATHCONV=1 DOCKTRINE_PATH_DIR=$(cygpath -w "$DIR") \
		powershell.exe -NoProfile -NonInteractive -Command '
		$ErrorActionPreference = "Stop"
		$dir = $env:DOCKTRINE_PATH_DIR
		$key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey("Environment", $true)
		$path = [string]$key.GetValue("Path", "", "DoNotExpandEnvironmentNames")
		$entries = @($path -split ";" | Where-Object { $_ })
		$have = @($entries | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd("\") })
		if ($have -contains $dir) { "there"; exit 0 }
		$key.SetValue("Path", (($entries + $dir) -join ";"), "ExpandString")
		$key.Close()
		# Tells Explorer, so new windows get it
		[Environment]::SetEnvironmentVariable("DOCKTRINE_PATH_DIR", $null, "User")
		"added"' </dev/null 2>/dev/null | tr -d '\r'
}

check_path() {
	NEW_WINDOW=""
	case ":$PATH:" in
	*":$DIR:"*)
		found=$(command -v docktrine 2>/dev/null || true)
		if [ -n "$found" ] && [ "$found" != "$DIR/docktrine" ] && [ "$found" != "$DIR/$BIN" ]; then
			printf '\n'
			warn "Another docktrine comes first on your PATH: $found"
			info "Remove it, or run $DIR/docktrine."
		fi
		# On Windows it may be only this window that has it
		[ "$OS" = windows ] || return 0
		;;
	*) NEW_WINDOW=1 ;;
	esac

	if [ "$OS" = windows ]; then
		NOW="export PATH=\"\$PATH\":$(quoted "$DIR")"
		if [ -z "${DOCKTRINE_NO_MODIFY_PATH:-}" ]; then
			case "$(windows_path || true)" in
			added) ok "Added $(cygpath -w "$DIR") to your Windows user PATH" && return 0 ;;
			there) return 0 ;;
			esac
			warn "Couldn't change your Windows user PATH."
		fi
		[ -n "$NEW_WINDOW" ] || return 0
		warn "$(cygpath -w "$DIR") isn't on your PATH. Add it under \"Edit environment variables for your account\"."
		return 0
	fi

	known=1
	shell_file || known=""
	# Under sudo, the startup file would be root's
	if [ -n "$known" ] && [ -z "${DOCKTRINE_NO_MODIFY_PATH:-}" ] &&
		{ [ "$(id -u)" != 0 ] || [ -z "${SUDO_USER:-}" ]; }; then
		if write_block; then
			ok "$DIR is added to your PATH in $FILE"
			return 0
		fi
		warn "Couldn't change $FILE."
	fi
	printf '\n'
	if [ -n "$known" ]; then
		warn "$DIR isn't on your PATH. Add this line to $FILE:"
		info "$LINE"
	else
		warn "$DIR isn't on your PATH. Add it in your shell's startup file."
		NOW=""
	fi
}

# ---------------------------------------------------------------- login

# cli runs the new CLI with only a login saved for this server: a key in the
# environment may be for another one
cli() { DOCKTRINE_API_URL="" DOCKTRINE_API_KEY="" "$DIR/$BIN" "$@"; }

# offer_login logs in when there's someone to ask, and fails when the
# command is still to be run
offer_login() {
	if cli whoami --api-url "$DOCKTRINE_URL" </dev/null >/dev/null 2>&1; then
		ok "You're logged in to $DOCKTRINE_URL"
		return 0
	fi
	[ -z "${DOCKTRINE_NO_LOGIN:-}" ] && [ -z "${DOCKTRINE_API_KEY:-}" ] || return 1
	# Piped into sh, stdin is the script: the terminal is /dev/tty
	[ -t 1 ] && (: </dev/tty) 2>/dev/null || return 1
	printf 'Log in to %s now? [Y/n] ' "$DOCKTRINE_URL"
	read -r answer </dev/tty || { printf '\n' && return 1; }
	case "$answer" in
	"" | [Yy] | [Yy][Ee][Ss]) ;;
	*) return 1 ;;
	esac
	# Ctrl-C at the hidden prompt mustn't leave the terminal hiding what's
	# typed
	tty_state=$(stty -g </dev/tty 2>/dev/null) || tty_state=""
	trap '[ -z "$tty_state" ] || stty "$tty_state" </dev/tty; exit 130' INT TERM
	status=0
	cli login "$DOCKTRINE_URL" </dev/tty || status=$?
	trap 'exit 130' INT TERM
	[ -z "$tty_state" ] || stty "$tty_state" </dev/tty 2>/dev/null || true
	return "$status"
}

finish() {
	printf '\n%s%s✓ The Docktrine CLI is ready.%s\n\n' "$GREEN" "$BOLD" "$RESET"
	if [ -n "$NEW_WINDOW" ] && [ -n "$NOW" ]; then
		printf 'Open a new terminal to use docktrine, or run this in this one:\n\n'
		printf '  %s\n\n' "$NOW"
	fi
	if ! offer_login; then
		printf 'Log in to this server, with an API key from %s%s/#/account%s:\n\n' "$CYAN" "$DOCKTRINE_URL" "$RESET"
		printf '  docktrine login %s\n' "$DOCKTRINE_URL"
	fi
	printf '\n'
	info "Later, \`docktrine update\` brings it up to date with the server."
	printf '\n'
}

main() {
	set -eu
	setup_colors
	check_url
	detect_platform
	download
	choose_dir
	install_binary
	check_path
	finish
}

main "$@"
