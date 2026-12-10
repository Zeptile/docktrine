#!/bin/sh
#
# Docktrine CLI installer
#
# Installs the docktrine command from your Docktrine server, the same
# version as the server, for macOS or Linux (Windows has cli.ps1):
#
#   curl -fsSL https://docktrine.example.com/cli.sh | sh
#
# It goes in /usr/local/bin (with sudo if needed), or ~/.local/bin when
# there's no sudo. To choose the directory:
#
#   curl -fsSL https://docktrine.example.com/cli.sh | DOCKTRINE_INSTALL_DIR=~/bin sh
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
	case "$os" in
	Linux) OS=linux ;;
	Darwin) OS=darwin ;;
	MINGW* | MSYS* | CYGWIN*)
		die "This script installs the CLI on macOS and Linux." \
			"On Windows, run this in PowerShell instead:" \
			"  irm $DOCKTRINE_URL/cli.ps1 | iex" ;;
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
	NAME="docktrine-$OS-$ARCH"
	TMP_DIR=$(mktemp -d 2>/dev/null || mktemp -d -t docktrine)
	trap 'rm -rf "$TMP_DIR"' EXIT
	trap 'exit 130' INT TERM

	step "Downloading the CLI for $OS/$ARCH from $DOCKTRINE_URL"
	if ! fetch "$DOCKTRINE_URL/cli/$NAME" "$TMP_DIR/docktrine"; then
		die "Couldn't download $DOCKTRINE_URL/cli/$NAME" \
			"Check that the address is right and that this machine can reach it:" \
			"  curl -I $DOCKTRINE_URL/cli/$NAME"
	fi

	if ! fetch "$DOCKTRINE_URL/cli/checksums.txt" "$TMP_DIR/checksums.txt"; then
		die "Couldn't download the checksums from $DOCKTRINE_URL/cli/checksums.txt"
	fi
	want=$(grep " $NAME\$" "$TMP_DIR/checksums.txt" | cut -d' ' -f1)
	got=$(sha256_of "$TMP_DIR/docktrine")
	if [ -z "$got" ]; then
		warn "No sha256sum, shasum or openssl here: skipping the checksum check"
	elif [ -z "$want" ] || [ "$want" != "$got" ]; then
		die "The download is damaged: its checksum doesn't match the server's." \
			"Run the command again. If it keeps happening, something between" \
			"here and $DOCKTRINE_URL is changing the file."
	else
		ok "Checksum verified"
	fi

	chmod 755 "$TMP_DIR/docktrine"
	if ! VERSION=$("$TMP_DIR/docktrine" --version 2>/dev/null); then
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
		mkdir -p "$DIR" 2>/dev/null || true
		[ -w "$DIR" ] && return 0
		command -v sudo >/dev/null 2>&1 && SUDO=sudo && return 0
		die "Can't write to $DIR." "Choose another DOCKTRINE_INSTALL_DIR, or run as a user that can."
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
	# Copy next to the old binary, then rename over it: a running docktrine
	# keeps working, and nothing ever sees half a file
	$SUDO cp "$TMP_DIR/docktrine" "$DIR/.docktrine.new" &&
		$SUDO chmod 755 "$DIR/.docktrine.new" &&
		$SUDO mv -f "$DIR/.docktrine.new" "$DIR/docktrine" ||
		die "Couldn't install to $DIR." \
			"Install somewhere you can write instead:" \
			"  curl -fsSL $DOCKTRINE_URL/cli.sh | DOCKTRINE_INSTALL_DIR=~/.local/bin sh"
	ok "Installed docktrine $VERSION to $DIR/docktrine"
}

check_path() {
	case ":$PATH:" in
	*":$DIR:"*) ;;
	*)
		printf '\n'
		warn "$DIR isn't on your PATH. Add it, e.g. in ~/.profile or ~/.zshrc:"
		info "export PATH=\"$DIR:\$PATH\""
		return 0
		;;
	esac
	found=$(command -v docktrine 2>/dev/null || true)
	if [ -n "$found" ] && [ "$found" != "$DIR/docktrine" ]; then
		printf '\n'
		warn "Another docktrine comes first on your PATH: $found"
		info "Remove it, or run $DIR/docktrine."
	fi
}

finish() {
	printf '\n%s%s✓ The Docktrine CLI is ready.%s\n\n' "$GREEN" "$BOLD" "$RESET"
	printf 'Point it at this server, with an API key from %s%s/#/account%s:\n\n' "$CYAN" "$DOCKTRINE_URL" "$RESET"
	printf '  export DOCKTRINE_API_URL=%s\n' "$DOCKTRINE_URL"
	printf '  export DOCKTRINE_API_KEY=<your key>\n'
	printf '  docktrine version\n\n'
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
