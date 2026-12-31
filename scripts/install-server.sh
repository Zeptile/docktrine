#!/usr/bin/env bash
#
# Docktrine server installer
#
# Turns this machine into a Docktrine gateway: installs Docker if needed,
# writes a docker-compose.yml and .env to /opt/docktrine, starts Docktrine
# and prints the first API key.
#
#   curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash
#
# Options go after `bash -s --`, e.g.
#
#   curl -fsSL .../install.sh | sudo bash -s -- --url https://docktrine.example.com
#
# Run it again any time: an existing install is left as it is, and newer
# releases are offered as an upgrade, after backing up data/.

# The release this script installs. The release workflow fills it in; when
# empty, the latest release on GitHub is used.
DOCKTRINE_VERSION=""

GITHUB_REPO="Zeptile/docktrine"
INSTALLER_URL="https://github.com/$GITHUB_REPO/releases/latest/download/install.sh"
DEFAULT_IMAGE_REPO="ghcr.io/zeptile/docktrine"
DEFAULT_DIR="/opt/docktrine"
DEFAULT_PORT=3000
HEALTH_TIMEOUT=180
LOG_FILE="/var/log/docktrine-install.log"

usage() {
	cat <<'EOF'
Usage: sudo bash install.sh [options]

Installs Docktrine on this machine, or upgrades an existing install.

Options:
  --url URL           Where people and nodes will reach Docktrine, e.g.
                      https://docktrine.example.com (asked if not given)
  --registry HOST     An external registry to push app images to instead of
                      Docktrine's built-in one (optional)
  --dir DIR           Install directory (default: /opt/docktrine)
  --port PORT         Port Docktrine listens on (default: 3000)
  --public            Listen on every address instead of 127.0.0.1 only.
                      Without TLS in front, API keys cross the network in
                      clear text
  --listen ADDR       Listen on this address and port instead, e.g.
                      172.17.0.1:3000 for a reverse proxy in Docker
  --proxy-network NET Join this Docker network, so a reverse proxy on it
                      forwards to http://docktrine:3000. By default the
                      installer looks for Nginx Proxy Manager, Traefik or
                      Caddy running in Docker and offers to join theirs
  --no-proxy-network  Don't look for a reverse proxy in Docker
  --letsencrypt-email EMAIL
                      Email for Let's Encrypt (optional): the load balancer
                      (or NPM) gives it with certificate requests
  --no-lb             Don't start Docktrine's load balancer, which serves
                      ports 80 and 443 on this machine and routes app
                      hostnames with automatic HTTPS. It starts when both
                      ports are free; turn it on later on the Routes page
  --no-firewall       Leave ufw and firewalld alone (by default, ports 80
                      and 443 are opened in them for the load balancer)
  --wireguard-endpoint NAME
                      Turn on Docktrine's private WireGuard network, which
                      nodes dial in to, with NAME (a DNS name pointing at
                      this machine, e.g. wg.example.com) as its address,
                      and open UDP 51820 in ufw or firewalld
  --wireguard         Open the port only (asks for the name when it can);
                      turn the network on later with: docktrine network
                      enable --endpoint <this machine's public name>
  --wireguard-port PORT
                      Another UDP port for it (default: 51820)
  --with-npm          Route app hostnames through Nginx Proxy Manager
                      instead of the load balancer
  --npm-url URL       Nginx Proxy Manager's admin API as Docktrine reaches it,
                      e.g. http://npm:81 (found for you when NPM runs here).
                      Implies --with-npm
  --npm-email EMAIL   NPM user Docktrine signs in as, to create proxy hosts and
                      certificates for apps. Its password is asked for, or
                      read from DOCKTRINE_NPM_PASSWORD in the environment.
                      Implies --with-npm
  --no-npm            Don't set up Nginx Proxy Manager (the default)
  --version VERSION   Install this release, e.g. v0.4.0 (default: latest)
  --upgrade [VERSION] Upgrade an existing install to VERSION or the latest
                      release, backing up data/ first
  --force             Allow installing an older release than the one running
  --image REPOSITORY  Pull Docktrine from this repository instead of
                      ghcr.io/zeptile/docktrine, e.g. a mirror. The tag is
                      the version
  --auto-update       Install new patch and minor releases every night
  --no-auto-update    Don't (the installer asks when neither is given)
  --migrate-npm       Move this gateway from Nginx Proxy Manager to Docktrine's
                      load balancer: check, upgrade if needed, put NPM behind
                      it, then move hostnames one at a time. Run it again to
                      carry on where it stopped
    --check           Only check, and say which hostnames can move; changes
                      nothing (it downloads the release's image)
    --only HOSTNAMES  Move only these, comma separated
    --skip HOSTNAMES  Leave these on NPM for now
    --allow-docker-socket
                      Mount this machine's Docker socket in Docktrine without
                      asking, which amounts to root here for whoever controls
                      Docktrine. Needed with -y or without a terminal
  --migrate-npm-undo  Put NPM back on ports 80 and 443 and turn the load
                      balancer off. Docktrine isn't downgraded
  --retire-npm        Stop NPM, once nothing is left on it
  -y, --yes           Don't ask questions or for confirmation
  -h, --help          Show this help

--url, --registry, --port, --public, --listen, --proxy-network, --no-lb,
--no-firewall and the --wireguard options only apply to a new install: an
upgrade never turns the load balancer or the network on, and `docktrine
network enable` prints the firewall command to run on an upgraded gateway. The NPM options also set up
NPM on an existing install that doesn't have it yet. Later, change them in <dir>/.env or
<dir>/docker-compose.yml and run: docker compose up -d
EOF
}

# Everything runs from main, at the end of the file, so a download cut
# short never runs half a script.

# ---------------------------------------------------------------- output

setup_colors() {
	if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != "dumb" ]; then
		BOLD=$'\033[1m' DIM=$'\033[2m' RED=$'\033[31m' GREEN=$'\033[32m'
		YELLOW=$'\033[33m' CYAN=$'\033[36m' RESET=$'\033[0m'
	else
		BOLD="" DIM="" RED="" GREEN="" YELLOW="" CYAN="" RESET=""
	fi
}

step() { printf '%s›%s %s\n' "$CYAN" "$RESET" "$*"; }
ok() { printf '%s✓%s %s\n' "$GREEN" "$RESET" "$*"; }
warn() { printf '%s!%s %s\n' "$YELLOW" "$RESET" "$*"; }
info() { printf '  %s%s%s\n' "$DIM" "$*" "$RESET"; }

die() {
	if [ "${UNATTENDED:-0}" = 1 ] || [ "${AUTO:-0}" = 1 ] || [ "${ANNOUNCED:-0}" = 1 ]; then
		write_status failed "$1" "${TARGET_VERSION:-}"
	fi
	printf '\n%s✗ %s%s\n' "$RED$BOLD" "$1" "$RESET" >&2
	shift
	for line in "$@"; do
		printf '  %s\n' "$line" >&2
	done
	printf '\n' >&2
	exit 1
}

# run_logged "description" command...: runs a slow command with its output
# in the log file, showing a spinner on a terminal
run_logged() {
	local label="$1"
	shift
	printf '\n==> %s: %s\n' "$(date '+%F %T')" "$*" >>"$LOG_FILE"
	if [ -t 1 ]; then
		"$@" >>"$LOG_FILE" 2>&1 &
		local pid=$! frames='⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏' i=0 status
		while kill -0 "$pid" 2>/dev/null; do
			printf '\r%s%s%s %s' "$CYAN" "${frames:i++%${#frames}:1}" "$RESET" "$label"
			sleep 0.1
		done
		wait "$pid" && status=0 || status=$?
		printf '\r\033[K'
		return "$status"
	fi
	step "$label"
	"$@" >>"$LOG_FILE" 2>&1
}

# have_tty: whether there's a terminal to ask questions on. Piped into
# bash, stdin is the script itself, so questions go to /dev/tty.
have_tty() {
	(: </dev/tty) 2>/dev/null
}

confirm() {
	[ "$ASSUME_YES" = 1 ] && return 0
	# With no terminal (automation), go ahead
	have_tty || return 0
	local answer
	printf '%s [Y/n] ' "$1"
	read -r answer </dev/tty || answer=""
	case "$answer" in
	"" | [Yy] | [Yy][Ee][Ss]) return 0 ;;
	*) return 1 ;;
	esac
}

# ask "question" [default]: prints the answer; the default with -y or no
# terminal
ask() {
	local answer=""
	if [ "$ASSUME_YES" = 1 ] || ! have_tty; then
		printf '%s' "${2:-}"
		return
	fi
	if [ -n "${2:-}" ]; then
		printf '%s [%s]: ' "$1" "$2" >/dev/tty
	else
		printf '%s: ' "$1" >/dev/tty
	fi
	read -r answer </dev/tty || answer=""
	printf '%s' "${answer:-${2:-}}"
}

# ask_secret PROMPT: like ask, without echoing what's typed
ask_secret() {
	local answer=""
	if [ "$ASSUME_YES" = 1 ] || ! have_tty; then
		return
	fi
	printf '%s: ' "$1" >/dev/tty
	read -rs answer </dev/tty || answer=""
	printf '\n' >/dev/tty
	printf '%s' "$answer"
}

# ---------------------------------------------------------------- versions

# normalize_version v0.4.0 | 0.4.0: prints v0.4.0
normalize_version() {
	case "$1" in
	v*) printf '%s' "$1" ;;
	[0-9]*) printf 'v%s' "$1" ;;
	*) printf '%s' "$1" ;;
	esac
}

is_release() {
	grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' <<<"$1"
}

# version_lt A B: whether release A is older than release B. A pre-release
# (v1.0.0-rc.1) is older than its release.
version_lt() {
	local a="${1#v}" b="${2#v}"
	[ "$a" = "$b" ] && return 1
	local abase="${a%%-*}" bbase="${b%%-*}"
	if [ "$abase" != "$bbase" ]; then
		[ "$(printf '%s\n%s\n' "$abase" "$bbase" | sort -V | head -n 1)" = "$abase" ]
		return
	fi
	case "$a" in
	*-*) ;;
	*) return 1 ;; # A is the release, B a pre-release of it
	esac
	case "$b" in
	*-*) ;;
	*) return 0 ;;
	esac
	[ "$(printf '%s\n%s\n' "$a" "$b" | sort -V | head -n 1)" = "$a" ]
}

# latest_release: the tag of the latest release on GitHub
latest_release() {
	# github.com/<repo>/releases/latest redirects to the newest release's
	# page, .../releases/tag/<tag>, or to the release list when there's none.
	# Unlike the API, it isn't rate limited and needs no JSON parsing.
	local out tag
	out="$(curl -fsSL -o /dev/null -w '%{url_effective}' --connect-timeout 15 --max-time 60 \
		"https://github.com/$GITHUB_REPO/releases/latest" 2>&1)" ||
		die "Couldn't find the latest Docktrine release on GitHub." \
			"${out##*$'\n'}" \
			"Check that this machine can reach github.com, or pick a release with --version vX.Y.Z" \
			"(see https://github.com/$GITHUB_REPO/releases)."
	case "$out" in
	*/releases/tag/*) tag="${out##*/releases/tag/}" ;;
	*)
		die "GitHub lists no Docktrine release yet." \
			"Pick a version with --version vX.Y.Z (see https://github.com/$GITHUB_REPO/releases)." ;;
	esac
	tag="${tag%%[?#]*}"
	is_release "$tag" || die "GitHub's latest release, $tag, isn't a version like v0.4.0." \
		"Pick a release with --version vX.Y.Z (see https://github.com/$GITHUB_REPO/releases)."
	printf '%s' "$tag"
}

# image_repo REF / image_tag REF: split an image reference such as
# registry.example.com:5000/team/docktrine:v1.0.0
image_repo() {
	local ref="${1%%@*}"
	case "${ref##*/}" in
	*:*) printf '%s' "${ref%:*}" ;;
	*) printf '%s' "$ref" ;;
	esac
}

image_tag() {
	local ref="${1%%@*}"
	case "${ref##*/}" in
	*:*) printf '%s' "${ref##*:}" ;;
	esac
}

# ---------------------------------------------------------------- checks

parse_args() {
	ASSUME_YES=0
	INSTALL_DIR="$DEFAULT_DIR"
	URL="" URL_SET=0
	REGISTRY="" REGISTRY_SET=0
	PORT="" PUBLIC=0 LISTEN_ARG=""
	PROXY_NETWORK="" PROXY_NETWORK_SET=0 PROXY_DETECT=1
	PROXY_CONTAINER="" PROXY_KIND="" PROXY_NETWORKS=""
	NPM_URL="" NPM_EMAIL="" NPM_PASSWORD="${DOCKTRINE_NPM_PASSWORD:-}" LE_EMAIL="" NPM_SETUP=0
	NO_NPM=0 LB_SETUP=1 NO_FIREWALL=0 ROUTER="" PORTS_BUSY="" FIREWALL=""
	WG_PORT="" WG_ENDPOINT=""
	VERSION="" UPGRADE=0 FORCE=0
	IMAGE_REPO=""
	AUTO_UPDATE="" AUTO=0 UNATTENDED=0 UPDATE_BY="nightly update" ANNOUNCED=0
	MIGRATE="" MCHECK=0 MONLY="" MSKIP="" ALLOW_SOCKET=0 MDIR=""
	while [ $# -gt 0 ]; do
		case "$1" in
		--url) URL="${2:-}"; URL_SET=1; shift 2 || shift ;;
		--url=*) URL="${1#*=}"; URL_SET=1; shift ;;
		--registry) REGISTRY="${2:-}"; REGISTRY_SET=1; shift 2 || shift ;;
		--registry=*) REGISTRY="${1#*=}"; REGISTRY_SET=1; shift ;;
		--dir) INSTALL_DIR="${2:-}"; shift 2 || shift ;;
		--dir=*) INSTALL_DIR="${1#*=}"; shift ;;
		--port) PORT="${2:-}"; shift 2 || shift ;;
		--port=*) PORT="${1#*=}"; shift ;;
		--public) PUBLIC=1; shift ;;
		--listen) LISTEN_ARG="${2:-}"; shift 2 || shift ;;
		--listen=*) LISTEN_ARG="${1#*=}"; shift ;;
		--proxy-network) PROXY_NETWORK="${2:-}"; PROXY_NETWORK_SET=1; shift 2 || shift ;;
		--proxy-network=*) PROXY_NETWORK="${1#*=}"; PROXY_NETWORK_SET=1; shift ;;
		--no-proxy-network) PROXY_DETECT=0; shift ;;
		--npm-url) NPM_URL="${2:-}"; NPM_SETUP=1; shift 2 || shift ;;
		--npm-url=*) NPM_URL="${1#*=}"; NPM_SETUP=1; shift ;;
		--npm-email) NPM_EMAIL="${2:-}"; NPM_SETUP=1; shift 2 || shift ;;
		--npm-email=*) NPM_EMAIL="${1#*=}"; NPM_SETUP=1; shift ;;
		--with-npm) NPM_SETUP=1; shift ;;
		--no-lb) LB_SETUP=0; shift ;;
		--no-firewall) NO_FIREWALL=1; shift ;;
		--wireguard) WG_PORT="${WG_PORT:-51820}"; shift ;;
		--wireguard-port) WG_PORT="${2:-}"; shift 2 || shift ;;
		--wireguard-endpoint) WG_ENDPOINT="${2:-}"; WG_PORT="${WG_PORT:-51820}"; shift 2 || shift ;;
		--wireguard-endpoint=*) WG_ENDPOINT="${1#*=}"; WG_PORT="${WG_PORT:-51820}"; shift ;;
		--letsencrypt-email) LE_EMAIL="${2:-}"; shift 2 || shift ;;
		--letsencrypt-email=*) LE_EMAIL="${1#*=}"; shift ;;
		--no-npm) NO_NPM=1; shift ;;
		--version) VERSION="${2:-}"; shift 2 || shift ;;
		--version=*) VERSION="${1#*=}"; shift ;;
		--upgrade)
			UPGRADE=1
			shift
			# The version is optional
			if [ $# -gt 0 ] && [ "${1#-}" = "$1" ]; then
				VERSION="$1"
				shift
			fi
			;;
		--upgrade=*) UPGRADE=1; VERSION="${1#*=}"; shift ;;
		--force) FORCE=1; shift ;;
		--image) IMAGE_REPO="${2:-}"; shift 2 || shift ;;
		--image=*) IMAGE_REPO="${1#*=}"; shift ;;
		--auto-update) AUTO_UPDATE=true; shift ;;
		--no-auto-update) AUTO_UPDATE=false; shift ;;
		# Run by docktrine-update.service: update if a release is due
		--auto) AUTO=1; ASSUME_YES=1; shift ;;
		# An upgrade nobody watches: rolls back by itself when it fails
		--unattended) UNATTENDED=1; ASSUME_YES=1; shift ;;
		--by) UPDATE_BY="${2:-}"; shift 2 || shift ;;
		--migrate-npm) MIGRATE=migrate; shift ;;
		--migrate-npm-undo) MIGRATE=undo; shift ;;
		--retire-npm) MIGRATE=retire; shift ;;
		--check) MCHECK=1; shift ;;
		--only) MONLY="${MONLY:+$MONLY,}${2:-}"; shift 2 || shift ;;
		--only=*) MONLY="${MONLY:+$MONLY,}${1#*=}"; shift ;;
		--skip) MSKIP="${MSKIP:+$MSKIP,}${2:-}"; shift 2 || shift ;;
		--skip=*) MSKIP="${MSKIP:+$MSKIP,}${1#*=}"; shift ;;
		--allow-docker-socket) ALLOW_SOCKET=1; shift ;;
		-y | --yes) ASSUME_YES=1; shift ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "Unknown option: $1" ;;
		esac
	done

	if [ "$MIGRATE" != migrate ] && { [ "$MCHECK" -eq 1 ] || [ -n "$MONLY$MSKIP" ] || [ "$ALLOW_SOCKET" -eq 1 ]; }; then
		die "--check, --only, --skip and --allow-docker-socket go with --migrate-npm."
	fi
	if [ "$NO_NPM" -eq 1 ]; then
		[ "$NPM_SETUP" -eq 0 ] || die "--no-npm can't go with --with-npm, --npm-url or --npm-email."
	fi

	URL="${URL%/}"
	if [ -n "$URL" ]; then
		case "$URL" in
		http://* | https://*) ;;
		*) die "--url must start with https:// (or http://): $URL" ;;
		esac
	fi
	if [ -n "$PORT" ]; then
		case "$PORT" in
		*[!0-9]* | "") die "--port must be a number: $PORT" ;;
		esac
		[ "$PORT" -ge 1 ] && [ "$PORT" -le 65535 ] || die "--port must be between 1 and 65535: $PORT"
	fi
	if [ -n "$WG_PORT" ]; then
		case "$WG_PORT" in
		*[!0-9]*) die "--wireguard-port must be a number: $WG_PORT" ;;
		esac
		[ "$WG_PORT" -ge 1 ] && [ "$WG_PORT" -le 65535 ] || die "--wireguard-port must be between 1 and 65535: $WG_PORT"
	fi
	if [ -n "$WG_ENDPOINT" ]; then
		valid_wg_endpoint "$WG_ENDPOINT" || die "--wireguard-endpoint takes a DNS name (or an address), without a port: $WG_ENDPOINT"
	fi
	if [ -n "$LISTEN_ARG" ]; then
		[ -z "$PORT" ] && [ "$PUBLIC" -eq 0 ] || die "--listen already says the address and port: leave out --port and --public."
		case "$LISTEN_ARG" in
		*[!0-9a-zA-Z.:_-]* | :* | *:) die "--listen takes an address and port, e.g. 172.17.0.1:3000: $LISTEN_ARG" ;;
		*:*) ;;
		*) die "--listen takes an address and port, e.g. 172.17.0.1:3000: $LISTEN_ARG" ;;
		esac
		case "${LISTEN_ARG##*:}" in
		*[!0-9]*) die "--listen takes an address and port, e.g. 172.17.0.1:3000: $LISTEN_ARG" ;;
		esac
	fi
	if [ "$PROXY_NETWORK_SET" -eq 1 ]; then
		case "$PROXY_NETWORK" in
		"" | *[!0-9a-zA-Z._-]*) die "--proxy-network takes a Docker network name: $PROXY_NETWORK" ;;
		host | none) die "--proxy-network can't be $PROXY_NETWORK." \
			"A reverse proxy on the host's network reaches Docktrine at 127.0.0.1 already." ;;
		bridge) die "--proxy-network can't be Docker's default bridge: it has no container names." \
			"Use --listen <the bridge's gateway, often 172.17.0.1>:3000 instead." ;;
		esac
	fi
	NPM_URL="${NPM_URL%/}"
	if [ -n "$NPM_URL" ]; then
		case "$NPM_URL" in
		http://* | https://*) ;;
		*) die "--npm-url must start with http:// or https://: $NPM_URL" ;;
		esac
	fi
	case "$LE_EMAIL" in
	"" | ?*@?*.?*) ;;
	*) die "--letsencrypt-email isn't an email address: $LE_EMAIL" ;;
	esac
	case "$NPM_PASSWORD" in
	*"'"*) die "The NPM password contains a single quote, which .env can't hold as is." \
		"Give Docktrine's NPM user a password without one." ;;
	esac
	[ -n "$INSTALL_DIR" ] || die "--dir needs a directory."
	case "$INSTALL_DIR" in
	/*) ;;
	*) INSTALL_DIR="$(pwd)/$INSTALL_DIR" ;;
	esac
	INSTALL_DIR="${INSTALL_DIR%/}"

	if [ -n "$IMAGE_REPO" ]; then
		# A tag on --image picks the version too
		local tag
		tag="$(image_tag "$IMAGE_REPO")"
		if [ -n "$tag" ]; then
			if [ -n "$VERSION" ] && [ "$(normalize_version "$VERSION")" != "$(normalize_version "$tag")" ]; then
				die "--image has the tag $tag but --version is $VERSION." "Give the repository without a tag; the tag is the version."
			fi
			VERSION="$tag"
			IMAGE_REPO="$(image_repo "$IMAGE_REPO")"
		fi
	fi
	if [ -n "$VERSION" ]; then
		VERSION="$(normalize_version "$VERSION")"
		is_release "$VERSION" || die "Not a release version: $VERSION" "Versions look like v0.4.0 (see https://github.com/$GITHUB_REPO/releases)."
	fi
}

check_system() {
	if [ "$(id -u)" -ne 0 ]; then
		die "This installer needs root." \
			"Run it with sudo: curl -fsSL <url> | sudo bash"
	fi
	if [ "$(uname -s)" != "Linux" ]; then
		die "The Docktrine server runs on Linux; this is $(uname -s)."
	fi
	case "$(uname -m)" in
	x86_64 | amd64) ;;
	aarch64 | arm64)
		warn "arm64 server images are built on request; if this release has none, the image pull will fail."
		info "Check with: docker manifest inspect ghcr.io/zeptile/docktrine:<version>"
		;;
	*) die "The Docktrine server image is built for x86_64 (and arm64 on request); this is $(uname -m)." ;;
	esac
	command -v curl >/dev/null 2>&1 || die "curl is missing." "Install it with your package manager, then run this again."
	command -v tar >/dev/null 2>&1 || die "tar is missing." "Install it with your package manager, then run this again."

	OS_NAME="Linux"
	if [ -r /etc/os-release ]; then
		# shellcheck disable=SC1091
		OS_NAME="$(. /etc/os-release && echo "${PRETTY_NAME:-${NAME:-Linux}}")"
	fi

	: >>"$LOG_FILE" 2>/dev/null || LOG_FILE="$(mktemp)"
	chmod 600 "$LOG_FILE" 2>/dev/null || true
}

docker_ready() {
	command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1
}

# env_value NAME: a value from the install's .env, unquoted
env_value() {
	[ -f "$INSTALL_DIR/.env" ] || return 0
	sed -n "s/^[[:space:]]*$1=//p" "$INSTALL_DIR/.env" | tail -n 1 |
		sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'\$/\1/"
}

# detect_install: sets INSTALLED, CURRENT_IMAGE and CURRENT_VERSION (empty
# when it can't be told, e.g. an image tagged latest from before releases)
detect_install() {
	INSTALLED=0 CURRENT_IMAGE="" CURRENT_VERSION=""
	[ -f "$INSTALL_DIR/.env" ] || return 0
	INSTALLED=1
	CURRENT_IMAGE="$(env_value DOCKTRINE_IMAGE)"
	if [ -z "$CURRENT_IMAGE" ] && docker_ready; then
		# Installed by hand, with the image given on the command line
		CURRENT_IMAGE="$(docker inspect -f '{{.Config.Image}}' docktrine 2>/dev/null || true)"
	fi
	[ -n "$CURRENT_IMAGE" ] || return 0
	local tag
	tag="$(normalize_version "$(image_tag "$CURRENT_IMAGE")")"
	if is_release "$tag"; then
		CURRENT_VERSION="$tag"
	elif docker_ready; then
		# Releases are labelled with their version, whatever the tag
		tag="$(docker image inspect -f '{{ index .Config.Labels "org.opencontainers.image.version" }}' "$CURRENT_IMAGE" 2>/dev/null || true)"
		is_release "$tag" && CURRENT_VERSION="$tag"
	fi
	return 0
}

# decide: works out what this run does. Sets ACTION (install, upgrade,
# downgrade, keep), TARGET_VERSION and TARGET_IMAGE.
decide() {
	detect_install

	# The compose project and container are both named docktrine, so there's
	# one install per machine. Find it when --dir points elsewhere.
	local other=""
	if [ "$INSTALLED" -eq 0 ] && docker_ready; then
		other="$(docker inspect -f '{{ index .Config.Labels "com.docker.compose.project.working_dir" }}' docktrine 2>/dev/null || true)"
		[ "$other" != "$INSTALL_DIR" ] || other=""
	fi
	if [ -n "$other" ]; then
		die "Docktrine is already installed in $other." \
			"To upgrade or check on it, run this again with --dir $other"
	fi
	if [ "$INSTALLED" -eq 0 ] && [ "$UPGRADE" -eq 1 ]; then
		die "There's no Docktrine install in $INSTALL_DIR to upgrade." \
			"Pass --dir if it's somewhere else, or leave out --upgrade to install."
	fi

	if [ -n "$VERSION" ]; then
		TARGET_VERSION="$VERSION"
	elif [ -n "$DOCKTRINE_VERSION" ] && [ "$UPGRADE" -eq 0 ]; then
		TARGET_VERSION="$(normalize_version "$DOCKTRINE_VERSION")"
	else
		TARGET_VERSION="$(latest_release)"
	fi

	# Keep the repository an install already pulls from (a mirror), unless
	# told otherwise; images from before releases switch to the official one
	local repo="$IMAGE_REPO"
	if [ -z "$repo" ] && [ -n "$CURRENT_IMAGE" ] && is_release "$(normalize_version "$(image_tag "$CURRENT_IMAGE")")"; then
		repo="$(image_repo "$CURRENT_IMAGE")"
	fi
	TARGET_IMAGE="${repo:-$DEFAULT_IMAGE_REPO}:$TARGET_VERSION"

	if [ "$INSTALLED" -eq 0 ]; then
		ACTION=install
	elif [ "$CURRENT_IMAGE" = "$TARGET_IMAGE" ]; then
		ACTION=keep
	elif [ -n "$CURRENT_VERSION" ] && version_lt "$TARGET_VERSION" "$CURRENT_VERSION"; then
		ACTION=downgrade
	else
		# Newer, or the same release from another repository (--image)
		ACTION=upgrade
	fi

	if [ "$ACTION" = downgrade ] && [ "$FORCE" -eq 0 ]; then
		if [ "$UPGRADE" -eq 0 ] && [ -z "$VERSION" ]; then
			# Re-run with nothing asked for: the running release is newer
			# than this script's, so leave it
			ACTION=keep
			KEEP_NOTE="Docktrine $CURRENT_VERSION is newer than $TARGET_VERSION, the release this installer is for."
		else
			die "Docktrine $CURRENT_VERSION is installed; $TARGET_VERSION is older." \
				"A release may refuse a database a newer one has opened, so going back needs the" \
				"data/ backup made before the upgrade (see $INSTALL_DIR/backups)." \
				"To install $TARGET_VERSION anyway, add --force."
		fi
	fi

	# Going back means going back to the database as that release left it:
	# the backup taken when upgrading from it. A release refuses a database
	# a newer one has opened, so without one it can't start.
	RESTORE=""
	if [ "$ACTION" = downgrade ]; then
		RESTORE="$(ls -1t "$INSTALL_DIR/backups/data-$TARGET_VERSION-"*.tar.gz 2>/dev/null | head -n 1 || true)"
		if [ -z "$RESTORE" ] && [ "$(env_value DOCKTRINE_ALLOW_DOWNGRADE)" != "true" ]; then
			die "There's no backup of data/ from $TARGET_VERSION in $INSTALL_DIR/backups, and" \
				"$TARGET_VERSION will refuse a database $CURRENT_VERSION has opened." \
				"Restore a backup of data/ from $TARGET_VERSION yourself, or, to run it on the current" \
				"database at your own risk, set DOCKTRINE_ALLOW_DOWNGRADE=true in $INSTALL_DIR/.env" \
				"and run this again."
		fi
	fi

	# A newer release found on a plain re-run: ask, since upgrades should be
	# deliberate. Without a terminal, only --upgrade or -y upgrade.
	if [ "$ACTION" = upgrade ] && [ "$UPGRADE" -eq 0 ] && [ -z "$VERSION" ] && [ "$ASSUME_YES" -eq 0 ]; then
		printf '\n'
		ok "Docktrine ${CURRENT_VERSION:-($CURRENT_IMAGE)} is installed in $INSTALL_DIR"
		if ! have_tty; then
			info "$TARGET_VERSION is available. To upgrade, run this again with --upgrade."
			ACTION=keep
			KEEP_NOTE=""
		else
			local answer
			printf '%s is available. Upgrade now? (data/ is backed up first) [y/N] ' "$TARGET_VERSION"
			read -r answer </dev/tty || answer=""
			case "$answer" in
			[Yy] | [Yy][Ee][Ss]) ;;
			*) ACTION=keep ;;
			esac
		fi
		if [ "$ACTION" = keep ]; then
			# Leave the install exactly as it is
			TARGET_IMAGE="$CURRENT_IMAGE"
			TARGET_VERSION="$CURRENT_VERSION"
		fi
	fi
}

# ---------------------------------------------------------------- plan

# detect_proxy: looks for a reverse proxy running in Docker on this
# machine, which can't reach a port Docktrine publishes on 127.0.0.1. Sets
# PROXY_CONTAINER, PROXY_KIND and PROXY_NETWORKS (its networks, space
# separated; empty when it uses the host's network).
detect_proxy() {
	PROXY_CONTAINER="" PROXY_KIND="" PROXY_NETWORKS=""
	docker_ready || return 0
	local name image kind
	while IFS=$'\t' read -r name image; do
		# Docktrine's own ingress, when this machine is also a node, and
		# Docktrine itself
		case "$name" in docktrine | docktrine-ingress) continue ;; esac
		case "$image" in
		*nginx-proxy-manager*) kind="Nginx Proxy Manager" ;;
		*traefik*) kind="Traefik" ;;
		*caddy*) kind="Caddy" ;;
		*) continue ;;
		esac
		PROXY_CONTAINER="$name" PROXY_KIND="$kind"
		break
	done < <(docker ps --format '{{.Names}}{{"\t"}}{{.Image}}' 2>/dev/null || true)
	[ -n "$PROXY_CONTAINER" ] || return 0
	local net
	for net in $(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$PROXY_CONTAINER" 2>/dev/null || true); do
		case "$net" in host | none) continue ;; esac
		PROXY_NETWORKS="${PROXY_NETWORKS:+$PROXY_NETWORKS }$net"
	done
}

# bridge_gateway: the host's address on Docker's default bridge (docker0),
# which containers can reach and other machines can't
bridge_gateway() {
	local ip
	for ip in $(docker network inspect bridge -f '{{range .IPAM.Config}}{{.Gateway}} {{end}}' 2>/dev/null || true); do
		case "$ip" in
		*:*) ;;
		*) printf '%s' "$ip"; return 0 ;;
		esac
	done
}

# choose_proxy_network: with a reverse proxy found in Docker, decide how it
# reaches Docktrine. On a network of its own: join it, and the proxy
# forwards to http://docktrine:3000. On the default bridge, which has no
# container names: listen on the host's address there.
choose_proxy_network() {
	[ "$PROXY_NETWORK_SET" -eq 0 ] && [ "$PROXY_DETECT" -eq 1 ] && [ -z "$LISTEN_ARG" ] && [ "$PUBLIC" -eq 0 ] || return 0
	detect_proxy
	[ -n "$PROXY_CONTAINER" ] && [ -n "$PROXY_NETWORKS" ] || return 0

	local net="" n answer=y gateway
	for n in $PROXY_NETWORKS; do
		[ "$n" = bridge ] || { net="$n"; break; }
	done

	printf '\n'
	if [ -z "$net" ]; then
		gateway="$(bridge_gateway)"
		[ -n "$gateway" ] || return 0
		info "$PROXY_KIND runs in Docker (container $PROXY_CONTAINER) on the default bridge network,"
		info "so it can't reach 127.0.0.1 on this machine. Docktrine can listen on $gateway instead,"
		info "this machine's address on that network, which other machines can't reach."
		if [ "$ASSUME_YES" -eq 0 ] && have_tty; then
			printf 'Listen on %s:%s? [Y/n] ' "$gateway" "$PORT"
			read -r answer </dev/tty || answer=y
		fi
		case "${answer:-y}" in
		[Nn]*) ;;
		*) LISTEN="$gateway:$PORT" ;;
		esac
		return 0
	fi

	info "$PROXY_KIND runs in Docker (container $PROXY_CONTAINER), so it can't reach 127.0.0.1"
	info "on this machine. Docktrine can join its network, $net, and $PROXY_KIND then"
	info "forwards to http://docktrine:3000."
	if [ "$ASSUME_YES" -eq 0 ] && have_tty; then
		printf 'Join %s? [Y/n] ' "$net"
		read -r answer </dev/tty || answer=y
	fi
	case "${answer:-y}" in
	[Nn]*) ;;
	*) PROXY_NETWORK="$net" ;;
	esac
}

# npm_container: the Nginx Proxy Manager container running here, if any
npm_container() {
	if [ "$PROXY_KIND" = "Nginx Proxy Manager" ]; then
		printf '%s' "$PROXY_CONTAINER"
		return
	fi
	docker_ready || return 0
	local name image
	while IFS=$'\t' read -r name image; do
		case "$image" in
		*nginx-proxy-manager*) printf '%s' "$name"; return ;;
		esac
	done < <(docker ps --format '{{.Names}}{{"\t"}}{{.Image}}' 2>/dev/null || true)
}

# npm_url_for CONTAINER NETWORK: NPM's admin API as Docktrine reaches it.
# On a shared network, by container name; otherwise through the host, when
# NPM publishes its admin port there.
npm_url_for() {
	local container="$1" network="$2" published
	if [ -n "$network" ]; then
		printf 'http://%s:81' "$container"
		return
	fi
	published="$(docker port "$container" 81/tcp 2>/dev/null | head -n 1 || true)"
	if [ -n "$published" ]; then
		printf 'http://host.docker.internal:%s' "${published##*:}"
	fi
}

# ask_npm NETWORK: Nginx Proxy Manager settings. Docktrine signs in to NPM
# to create a proxy host and certificate for each app hostname.
ask_npm() {
	[ "$NPM_SETUP" -eq 1 ] || return 0
	local container network="$1"
	container="$(npm_container)"
	if [ -z "$NPM_URL" ] && [ -n "$container" ]; then
		NPM_URL="$(npm_url_for "$container" "$network")"
	fi
	[ -n "$NPM_URL" ] || return 0
	if [ -z "$NPM_EMAIL" ] && { [ "$ASSUME_YES" -eq 1 ] || ! have_tty; }; then
		# Nothing to sign in with: leave NPM for later
		NPM_URL=""
		return 0
	fi

	if [ -z "$NPM_EMAIL" ]; then
		printf '\n'
		info "Docktrine can create a proxy host and certificate in Nginx Proxy Manager for"
		info "each app hostname. It reaches NPM at $NPM_URL and signs in as an NPM"
		info "user: better a dedicated one than your admin account. Leave the email empty"
		info "to set this up later in .env."
		NPM_EMAIL="$(ask "NPM user email")"
		if [ -z "$NPM_EMAIL" ]; then
			NPM_URL=""
			return 0
		fi
	fi
	while [ -z "$NPM_PASSWORD" ]; do
		NPM_PASSWORD="$(ask_secret "NPM password for $NPM_EMAIL")"
		[ -n "$NPM_PASSWORD" ] || { have_tty && [ "$ASSUME_YES" -eq 0 ] || break; }
		case "$NPM_PASSWORD" in
		*"'"*)
			warn "That password contains a single quote, which .env can't hold as is. Pick another for this user."
			NPM_PASSWORD=""
			;;
		esac
	done
	if [ -z "$LE_EMAIL" ]; then
		LE_EMAIL="$(ask "Email for Let's Encrypt certificates" "$NPM_EMAIL")"
	fi
}

# npm_settings_for_existing: an install without NPM set up, next to a
# running NPM: offer to set it up now
npm_settings_for_existing() {
	[ "$NPM_SETUP" -eq 1 ] || return 0
	[ -z "$(env_value DOCKTRINE_NPM_URL)" ] || return 0
	local container network="" net
	container="$(npm_container)"
	[ -n "$container" ] || [ -n "$NPM_URL" ] || return 0
	if [ -n "$container" ] && [ -z "$NPM_URL" ]; then
		# Shares a network with NPM?
		for net in $(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$container" 2>/dev/null || true); do
			case "$net" in host | none | bridge) continue ;; esac
			case " $(docker network inspect -f '{{range .Containers}}{{.Name}} {{end}}' "$net" 2>/dev/null || true) " in
			*" docktrine "*) network="$net"; break ;;
			esac
		done
	fi
	if [ -z "$NPM_EMAIL" ]; then
		have_tty && [ "$ASSUME_YES" -eq 0 ] || {
			info "Nginx Proxy Manager isn't set up in $INSTALL_DIR/.env: run this again in a terminal, or pass --npm-email."
			return 0
		}
		local answer
		printf '\n'
		printf 'Nginx Proxy Manager runs here, but Docktrine isn'"'"'t set up to use it. Set it up now? [Y/n] '
		read -r answer </dev/tty || answer=n
		case "${answer:-y}" in
		[Nn]*) return 0 ;;
		esac
	fi
	ask_npm "$network"
	if [ -z "$NPM_URL" ] && [ -n "$NPM_EMAIL" ]; then
		warn "Couldn't tell how Docktrine reaches Nginx Proxy Manager ($container doesn't publish port 81)."
		info "Pass --npm-url, or set DOCKTRINE_NPM_URL in $INSTALL_DIR/.env yourself."
		NPM_EMAIL=""
	fi
}

listen_text() {
	case "$1" in
	*:*) printf '%s' "$1" ;;
	*) printf 'every address, port %s' "$1" ;;
	esac
}

ask_settings() {
	ask_auto_update
	if [ "$ACTION" != install ]; then
		if [ "$URL_SET" -eq 1 ] || [ "$REGISTRY_SET" -eq 1 ] || [ -n "$PORT" ] || [ "$PUBLIC" -eq 1 ] ||
			[ -n "$LISTEN_ARG" ] || [ "$PROXY_NETWORK_SET" -eq 1 ]; then
			warn "Docktrine is already installed, so --url, --registry, --port, --public, --listen and --proxy-network are ignored."
			info "Change them in $INSTALL_DIR/.env (DOCKTRINE_URL, DOCKTRINE_REGISTRY, DOCKTRINE_LISTEN),"
			info "then run: cd $INSTALL_DIR && docker compose up -d"
		fi
		if [ -n "$WG_PORT" ]; then
			warn "Docktrine is already installed, so the --wireguard options are ignored."
			info "Turn the network on with: docktrine network enable --endpoint <this machine's public name>"
			info "(it prints the firewall command to run here)."
			WG_PORT="" WG_ENDPOINT=""
		fi
		npm_settings_for_existing
		return 0
	fi
	PORT="${PORT:-$DEFAULT_PORT}"
	if [ -n "$LISTEN_ARG" ]; then
		LISTEN="$LISTEN_ARG"
	elif [ "$PUBLIC" -eq 1 ]; then
		LISTEN="$PORT"
	else
		LISTEN="127.0.0.1:$PORT"
	fi
	if [ "$PROXY_NETWORK_SET" -eq 1 ] && docker_ready && ! docker network inspect "$PROXY_NETWORK" >/dev/null 2>&1; then
		die "There's no Docker network called $PROXY_NETWORK." "See: docker network ls"
	fi
	choose_router
	if [ "$ROUTER" = lb ]; then
		detect_firewall
	else
		choose_proxy_network
		ask_npm "$PROXY_NETWORK"
		[ -z "$WG_PORT" ] || detect_firewall
	fi

	[ "$ASSUME_YES" -eq 0 ] && have_tty || return 0
	if [ "$URL_SET" -eq 0 ]; then
		if [ "$ROUTER" = lb ]; then
			printf '\nThe address people and new nodes will open Docktrine at, e.g.\n'
			printf 'https://docktrine.example.com. Point its DNS at this machine: the load\n'
			printf 'balancer gets it a certificate. Leave it empty to set it later in %s/.env.\n' "$INSTALL_DIR"
		else
			printf '\nThe address people and new nodes will open Docktrine at, usually through a\n'
			printf 'reverse proxy with TLS, e.g. https://docktrine.example.com. Leave it empty\n'
			printf 'to set it later in %s/.env.\n' "$INSTALL_DIR"
		fi
		while :; do
			URL="$(ask "Public URL")"
			URL="${URL%/}"
			case "$URL" in
			"" | http://* | https://*) break ;;
			*) warn "Start it with https:// (or http://)." ;;
			esac
		done
	fi
	if [ "$REGISTRY_SET" -eq 0 ]; then
		printf '\nDocktrine keeps your app images in its own registry, at %s, behind\n' "$(url_host "${URL:-https://docktrine.example.com}")"
		printf 'the same certificate. Leave this empty to use it (recommended), or name an\n'
		printf 'external registry to push to instead, e.g. ghcr.io/your-org.\n'
		REGISTRY="$(ask "External image registry (empty for the built-in one)")"
	fi
	if [ -n "$WG_PORT" ] && [ -z "$WG_ENDPOINT" ]; then
		printf '\nNodes dial in to the private WireGuard network at a DNS name that points at\n'
		printf 'this machine, e.g. wg.example.com (not one behind a proxy such as Cloudflare'"'"'s:\n'
		printf 'it carries no UDP). Leave it empty to turn the network on later.\n'
		while :; do
			WG_ENDPOINT="$(ask "WireGuard name (optional)")"
			[ -z "$WG_ENDPOINT" ] || valid_wg_endpoint "$WG_ENDPOINT" && break
			warn "A DNS name (or an address), without a port."
		done
	fi
	if [ "$ROUTER" = lb ] && [ -z "$LE_EMAIL" ]; then
		printf '\nLet'"'"'s Encrypt can email you about certificates that fail to renew.\n'
		while :; do
			LE_EMAIL="$(ask "Email for Let's Encrypt (optional)")"
			case "$LE_EMAIL" in
			"" | ?*@?*.?*) break ;;
			*) warn "That isn't an email address." ;;
			esac
		done
	fi
}

show_plan() {
	printf '\n%sDocktrine server installer%s\n' "$BOLD" "$RESET"
	info "Machine:   $(hostname 2>/dev/null || echo localhost) ($OS_NAME)"
	info "Directory: $INSTALL_DIR"
	case "$ACTION" in
	install)
		info "Release:   $TARGET_VERSION"
		info "URL:       ${URL:-(not set yet)}"
		info "Registry:  ${REGISTRY:-built in, at $(url_host "${URL:-(DOCKTRINE_URL)}")}"
		;;
	keep)
		info "Release:   ${CURRENT_VERSION:-$CURRENT_IMAGE}, installed"
		;;
	*)
		info "Release:   ${CURRENT_VERSION:-$CURRENT_IMAGE} → $TARGET_VERSION"
		;;
	esac
	printf '\nThis will:\n'
	if docker_ready; then
		printf '  • use Docker %s, already installed\n' "$(docker version --format '{{.Server.Version}}' 2>/dev/null || echo '')"
	elif command -v docker >/dev/null 2>&1; then
		printf '  • start Docker, which is installed but not running\n'
	else
		printf '  • install Docker from get.docker.com\n'
	fi
	case "$ACTION" in
	install)
		printf '  • write docker-compose.yml and .env to %s\n' "$INSTALL_DIR"
		printf '  • start Docktrine (%s), listening on %s\n' "$TARGET_IMAGE" "$(listen_text "$LISTEN")"
		if [ -n "$PROXY_NETWORK" ]; then
			printf '  • join the Docker network %s, where your reverse proxy reaches it at http://docktrine:3000\n' "$PROXY_NETWORK"
		fi
		if [ -n "$NPM_URL" ] && [ -n "$NPM_EMAIL" ]; then
			printf '  • sign in to Nginx Proxy Manager at %s as %s\n' "$NPM_URL" "$NPM_EMAIL"
		fi
		printf '  • give Docktrine Docker'"'"'s socket, to run its load balancer on this machine\n'
		if [ "$ROUTER" = lb ]; then
			printf '  • start the load balancer on ports 80 and 443, with HTTPS certificates from\n'
			printf '    Let'"'"'s Encrypt for %s and your apps'"'"' hostnames\n' "$(url_host "${URL:-https://(DOCKTRINE_URL)}")"
			if [ -n "$FIREWALL" ]; then
				printf '  • allow TCP 80 and 443 and UDP 443 (HTTP/3) in %s\n' "$FIREWALL"
			fi
		fi
		if [ -n "$WG_ENDPOINT" ]; then
			printf '  • turn on the private WireGuard network (docktrine-wg), which nodes dial\n'
			printf '    in to at %s:%s/udp\n' "$WG_ENDPOINT" "$WG_PORT"
		fi
		if [ -n "$WG_PORT" ] && [ -n "$FIREWALL" ]; then
			printf '  • allow UDP %s in %s, for the private WireGuard network\n' "$WG_PORT" "$FIREWALL"
		fi
		;;
	keep)
		if [ -n "$NPM_URL" ] && [ -n "$NPM_EMAIL" ]; then
			printf '  • set Docktrine up to sign in to Nginx Proxy Manager at %s as %s\n' "$NPM_URL" "$NPM_EMAIL"
			printf '  • restart Docktrine with that\n'
		else
			printf '  • make sure Docktrine is running; nothing else changes\n'
		fi
		;;
	upgrade | downgrade)
		if [ -n "$NPM_URL" ] && [ -n "$NPM_EMAIL" ]; then
			printf '  • set Docktrine up to sign in to Nginx Proxy Manager at %s as %s\n' "$NPM_URL" "$NPM_EMAIL"
		fi
		printf '  • pull %s\n' "$TARGET_IMAGE"
		printf '  • stop Docktrine briefly and back up data/ and .env to %s/backups\n' "$INSTALL_DIR"
		printf '    (the last %s are kept, fewer when the disk is short)\n' "$KEEP_BACKUPS"
		if [ -n "${RESTORE:-}" ]; then
			printf '  • restore data/ from %s\n' "$RESTORE"
		fi
		printf '  • start %s\n' "$TARGET_VERSION"
		if [ "$ACTION" = downgrade ]; then
			printf '    %s(older than the running %s: --force)%s\n' "$YELLOW" "$CURRENT_VERSION" "$RESET"
		fi
		;;
	esac
	if [ "$AUTO_UPDATE" = true ]; then
		printf '  • install new patch and minor releases every night around 04:00 (systemd timer)\n'
	fi
	printf '\n'
	if [ "$ACTION" = install ] && [ "$PUBLIC" -eq 1 ]; then
		warn "--public: Docktrine will accept connections from any address on port $PORT."
		info "Without TLS in front, passwords and API keys cross the network in clear text,"
		info "and Docker's published ports bypass ufw and firewalld rules."
		printf '\n'
	fi
	if [ "$ACTION" = install ] && [ -n "$PORTS_BUSY" ]; then
		warn "Ports in use here: $PORTS_BUSY. The load balancer needs 80 and 443, so it stays off."
		info "Route hostnames with your own proxy, or free the ports and turn the load balancer"
		info "on under Routes (or run this again with --with-npm to use Nginx Proxy Manager)."
		printf '\n'
	fi
	if [ -n "${RESTORE:-}" ]; then
		warn "The database goes back to how it was when that backup was taken: deploys, users,"
		info "keys and secrets changed since are lost (they stay in the new backup of $CURRENT_VERSION)."
		printf '\n'
	elif [ "$ACTION" = downgrade ]; then
		warn "DOCKTRINE_ALLOW_DOWNGRADE is set: $TARGET_VERSION will run on a database $CURRENT_VERSION opened."
		printf '\n'
	fi
	confirm "Continue?" || die "Cancelled. Nothing was changed."
	printf '\n'
}

# ---------------------------------------------------------------- load balancer

# port_holder PORT: what listens on TCP PORT here, empty when nothing does
port_holder() {
	local port="$1" who=""
	if command -v ss >/dev/null 2>&1; then
		if [ -n "$(ss -Hltn "sport = :$port" 2>/dev/null)" ]; then
			who="$(ss -Hltnp "sport = :$port" 2>/dev/null | sed -n 's/.*users:(("\([^"]*\)".*/\1/p' | sort -u | paste -sd, -)"
			who="${who:-another program}"
		fi
	elif awk -v p="$(printf ':%04X' "$port")" '$4 == "0A" && substr($2, length($2) - 4) == p { found = 1 } END { exit !found }' \
		/proc/net/tcp /proc/net/tcp6 2>/dev/null; then
		who="another program"
	fi
	# Published by a container, which ss doesn't show without Docker's
	# userland proxy
	if [ -z "$who" ] && docker_ready; then
		who="$(docker ps --format '{{.Names}} {{.Ports}}' 2>/dev/null |
			awk -v p=":$port->" 'index($0, p) { print $1 }' | paste -sd, -)"
		[ -z "$who" ] || who="container $who"
	fi
	printf '%s' "$who"
}

# ports_busy: the ports the load balancer needs that something else holds,
# e.g. "80 (nginx), 443 (nginx)"
ports_busy() {
	local port who out=""
	for port in 80 443; do
		who="$(port_holder "$port")"
		[ -z "$who" ] || out="${out:+$out, }$port ($who)"
	done
	printf '%s' "$out"
}

# choose_router: how a new install routes app hostnames. Sets ROUTER (lb,
# npm, or empty for neither) and PORTS_BUSY.
choose_router() {
	ROUTER="" PORTS_BUSY=""
	if [ "$NPM_SETUP" -eq 1 ]; then
		ROUTER=npm
	elif [ "$LB_SETUP" -eq 1 ]; then
		PORTS_BUSY="$(ports_busy)"
		[ -n "$PORTS_BUSY" ] || ROUTER=lb
	fi
}

# detect_firewall: sets FIREWALL (ufw, firewalld or empty). Only a firewall
# that's already on is touched. The load balancer uses the host's network,
# so its ports go through the INPUT chain like any program's.
detect_firewall() {
	FIREWALL=""
	[ "$NO_FIREWALL" -eq 0 ] || return 0
	if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q '^Status: active'; then
		FIREWALL=ufw
	elif command -v firewall-cmd >/dev/null 2>&1 && [ "$(firewall-cmd --state 2>/dev/null)" = running ]; then
		FIREWALL=firewalld
	fi
}

# setup_firewall: opens TCP 80 and 443 and UDP 443 (HTTP/3), IPv4 and IPv6
setup_firewall() {
	[ -n "$FIREWALL" ] || return 0
	local rule failed=0
	for rule in 80/tcp 443/tcp 443/udp; do
		case "$FIREWALL" in
		ufw) ufw allow "$rule" comment 'docktrine-lb' >>"$LOG_FILE" 2>&1 || failed=1 ;;
		firewalld) firewall-cmd --permanent --add-port="$rule" >>"$LOG_FILE" 2>&1 || failed=1 ;;
		esac
	done
	if [ "$FIREWALL" = firewalld ]; then
		firewall-cmd --reload >>"$LOG_FILE" 2>&1 || failed=1
	fi
	FIREWALL_FAILED=$failed
	if [ "$failed" -eq 1 ]; then
		warn "Some $FIREWALL rules for ports 80 and 443 couldn't be added: see $LOG_FILE"
	else
		ok "Allowed TCP 80 and 443 and UDP 443 in $FIREWALL"
	fi
}

# setup_wg_firewall: opens the WireGuard network's UDP port (--wireguard),
# which the gateway's docktrine-wg listens on once the network is on
setup_wg_firewall() {
	[ -n "$WG_PORT" ] && [ -n "$FIREWALL" ] || return 0
	local failed=0
	case "$FIREWALL" in
	ufw) ufw allow "$WG_PORT/udp" comment 'docktrine-wg' >>"$LOG_FILE" 2>&1 || failed=1 ;;
	firewalld)
		firewall-cmd --permanent --add-port="$WG_PORT/udp" >>"$LOG_FILE" 2>&1 || failed=1
		firewall-cmd --reload >>"$LOG_FILE" 2>&1 || failed=1
		;;
	esac
	if [ "$failed" -eq 1 ]; then
		warn "The $FIREWALL rule for UDP $WG_PORT couldn't be added: see $LOG_FILE"
	else
		ok "Allowed UDP $WG_PORT in $FIREWALL, for the WireGuard network"
	fi
}

# wait_lb: waits for Docktrine to start the docktrine-lb container, which
# pulls its image first
wait_lb() {
	local start=$SECONDS
	while [ $((SECONDS - start)) -lt "$HEALTH_TIMEOUT" ]; do
		[ "$(docker inspect -f '{{.State.Running}}' docktrine-lb 2>/dev/null)" != true ] || return 0
		sleep 2
	done
	return 1
}

# wait_wg: waits for Docktrine to start docktrine-wg and bring up wg0
wait_wg() {
	local start=$SECONDS
	while [ $((SECONDS - start)) -lt "$HEALTH_TIMEOUT" ]; do
		if [ "$(docker inspect -f '{{.State.Running}}' docktrine-wg 2>/dev/null)" = true ] &&
			docker exec docktrine-wg ip link show wg0 >/dev/null 2>&1; then
			return 0
		fi
		sleep 2
	done
	return 1
}

# valid_wg_endpoint NAME: a DNS name or an IPv4 address, without a port
valid_wg_endpoint() {
	case "$1" in
	"" | *[!0-9a-zA-Z.-]* | .* | *. | -*) return 1 ;;
	esac
}

# ---------------------------------------------------------------- docker

install_docker() {
	if docker_ready; then
		ok "Docker $(docker version --format '{{.Server.Version}}' 2>/dev/null) is running"
		ensure_compose
		return
	fi

	if ! command -v docker >/dev/null 2>&1; then
		local script
		script="$(mktemp)"
		if ! curl -fsSL --connect-timeout 15 https://get.docker.com -o "$script"; then
			rm -f "$script"
			die "Couldn't download Docker's installer from get.docker.com." \
				"Install Docker yourself (https://docs.docker.com/engine/install/), then run this again."
		fi
		if ! run_logged "Installing Docker (this takes a minute or two)" sh "$script"; then
			rm -f "$script"
			tail -n 15 "$LOG_FILE" | sed 's/^/    /' >&2
			die "Docker's installer failed." \
				"The full log is in $LOG_FILE." \
				"If your distribution isn't supported by get.docker.com, install Docker from" \
				"https://docs.docker.com/engine/install/ and run this again."
		fi
		rm -f "$script"
		ok "Installed Docker"
	fi

	start_service docker
	local i
	for i in $(seq 1 30); do
		docker_ready && break
		sleep 1
	done
	docker_ready || die "Docker is installed but isn't running." \
		"Check: systemctl status docker  (log: $LOG_FILE)"
	ok "Docker $(docker version --format '{{.Server.Version}}' 2>/dev/null) is running"
	ensure_compose
}

install_compose_plugin() {
	if command -v apt-get >/dev/null 2>&1; then
		DEBIAN_FRONTEND=noninteractive apt-get install -y docker-compose-plugin
	elif command -v dnf >/dev/null 2>&1; then
		dnf install -y docker-compose-plugin
	elif command -v yum >/dev/null 2>&1; then
		yum install -y docker-compose-plugin
	elif command -v zypper >/dev/null 2>&1; then
		zypper --non-interactive install docker-compose
	elif command -v pacman >/dev/null 2>&1; then
		pacman -S --noconfirm docker-compose
	elif command -v apk >/dev/null 2>&1; then
		apk add docker-cli-compose
	else
		return 1
	fi
}

ensure_compose() {
	if ! docker compose version >/dev/null 2>&1; then
		run_logged "Installing the Docker Compose plugin" install_compose_plugin || true
		docker compose version >/dev/null 2>&1 ||
			die "Docker Compose isn't available (docker compose version fails)." \
				"Install the Compose plugin (https://docs.docker.com/compose/install/linux/), then run this again." \
				"Log: $LOG_FILE"
	fi
}

start_service() {
	if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
		systemctl enable --now "$1" >>"$LOG_FILE" 2>&1 || true
	elif command -v rc-service >/dev/null 2>&1; then
		rc-update add "$1" default >>"$LOG_FILE" 2>&1 || true
		rc-service "$1" start >>"$LOG_FILE" 2>&1 || true
	elif command -v service >/dev/null 2>&1; then
		service "$1" start >>"$LOG_FILE" 2>&1 || true
	fi
}

# compose ARGS...: docker compose in the install directory
compose() {
	# From the install directory: compose fails in a deleted working directory
	(cd "$INSTALL_DIR" && docker compose -f "$INSTALL_DIR/docker-compose.yml" "$@")
}

# ---------------------------------------------------------------- files

write_compose_file() {
	write_compose_base
	if [ -n "$PROXY_NETWORK" ]; then
		cat <<EOF
    # Your reverse proxy's network: it forwards to http://docktrine:3000
    networks:
      - default
      - proxy

networks:
  proxy:
    external: true
    name: $PROXY_NETWORK
EOF
	else
		cat <<'EOF'
    # If your reverse proxy runs in Docker, joining its network lets it
    # forward to http://docktrine:3000:
    # networks:
    #   - default
    #   - proxy

# networks:
#   proxy:
#     external: true
#     name: <your proxy's network, see `docker network ls`>
EOF
	fi
	cat <<'EOF'

volumes:
  # The load balancer's admin socket, shared with the docktrine-lb container
  docktrine-lb-admin:
    name: docktrine-lb-admin
EOF
}

write_compose_base() {
	cat <<'EOF'
# Docktrine control plane, written by the Docktrine installer. Yours to
# edit: running the installer again never overwrites it. The image and the
# address Docktrine listens on are set in .env. See
# https://github.com/Zeptile/docktrine/blob/main/deploy/README.md
name: docktrine

services:
  docktrine:
    image: ${DOCKTRINE_IMAGE:?set DOCKTRINE_IMAGE in .env}
    container_name: docktrine
    restart: unless-stopped
    env_file: .env
    # What it does as root, and nothing else: take and hand over files
    # (CHOWN, DAC_OVERRIDE, FOWNER), and run git and Compose's reading of
    # stacks as a user of their own (SETUID, SETGID, KILL)
    cap_drop: [ALL]
    cap_add: [CHOWN, DAC_OVERRIDE, FOWNER, KILL, SETGID, SETUID]
    security_opt: ["no-new-privileges:true"]
    pids_limit: 4096
    ports:
      # DOCKTRINE_LISTEN in .env: loopback by default, for a reverse proxy
      # with TLS in front
      - "${DOCKTRINE_LISTEN:-127.0.0.1:3000}:3000"
    volumes:
      # Database, secrets master key and the first API key. Back it up.
      - ./data:/app/data
      # SSH key, known_hosts and config for reaching the nodes; copied into
      # place with the right permissions at startup
      - ./ssh:/ssh:ro
      # The load balancer: Docktrine runs the docktrine-lb container on this
      # machine's Docker and loads its config through the admin socket.
      # Access to the socket is root on this machine.
      - /var/run/docker.sock:/var/run/docker.sock
      - docktrine-lb-admin:/run/docktrine-lb
    extra_hosts:
      # Lets Docktrine reach services on this machine itself, such as SSH
      # tunnel endpoints, a reverse proxy's admin API, or the load balancer
      # (to check the certificates it serves)
      - "host.docker.internal:host-gateway"
EOF
}

write_env_file() {
	local NPM_HINT
	NPM_HINT="$(npm_url_hint)"
	cat <<EOF
# Docktrine settings, written by the installer. Running it again never
# overwrites this file; upgrades only change DOCKTRINE_IMAGE. After editing,
# apply with: docker compose up -d
# All settings: https://github.com/Zeptile/docktrine/blob/main/docs/server.md

# The Docktrine image. Pinned to a release so upgrades are deliberate: run
# the installer with --upgrade to move to a newer one.
DOCKTRINE_IMAGE=$TARGET_IMAGE

# Where Docktrine listens on this machine (used by docker-compose.yml):
# 127.0.0.1:<port> for a reverse proxy on this machine, the Docker bridge's
# address (often 172.17.0.1:<port>) for one in a container, or just <port>
# for every address.
DOCKTRINE_LISTEN=$LISTEN

# Where people and new nodes reach Docktrine (through your reverse proxy).
# Install commands for nodes and invite links use it.
DOCKTRINE_URL=$URL

# App images go to Docktrine's built-in registry, at DOCKTRINE_URL's host
# (docktrine.example.com/<app>:<tag>), unless you set an external one here,
# e.g. registry.example.com or ghcr.io/your-org: then the CLI pushes builds
# there, and nodes pull from it. The built-in one keeps working either way.
DOCKTRINE_REGISTRY=$REGISTRY
# Set to false to turn the built-in registry off
DOCKTRINE_BUILTIN_REGISTRY=
# A hostname of the registry's own, e.g. one Cloudflare doesn't proxy, as
# its proxy caps uploads at 100 MB (default: DOCKTRINE_URL's host)
DOCKTRINE_REGISTRY_HOST=
# Only if the external registry needs a login to pull
DOCKTRINE_REGISTRY_USER=
DOCKTRINE_REGISTRY_PASSWORD=

# How app hostnames are routed, read on the first start only (then on the
# Routes page): lb runs Docktrine's load balancer on ports 80 and 443 with
# automatic HTTPS; npm or empty leaves it off, for Nginx Proxy Manager (below)
# or a proxy of your own.
DOCKTRINE_ROUTER=$ROUTER
# Email Let's Encrypt can write to about certificates (optional)
DOCKTRINE_LETSENCRYPT_EMAIL=$LE_EMAIL
# The private WireGuard network nodes dial in to, turned on at the first
# start only (then with docktrine network): the gateway's public DNS name
# (empty: off), its UDP port and the network's range (empty: 51820 and
# 10.88.0.0/16).
DOCKTRINE_NETWORK_ENDPOINT=$WG_ENDPOINT
DOCKTRINE_NETWORK_PORT=${WG_ENDPOINT:+$WG_PORT}
DOCKTRINE_NETWORK_CIDR=
# Docker's socket is mounted for the load balancer, not to make this
# machine a node: add it as one like any other if you want to.
DOCKTRINE_LOCAL_NODE=false

# Optional: Nginx Proxy Manager admin API, used to create proxy hosts and
# certificates for apps; without it, route app hostnames yourself. For NPM
# on this machine: http://host.docker.internal:81, or http://<container>:81
# when Docktrine shares a network with NPM's container. A dedicated NPM
# user is better than the admin account.
${NPM_HINT:+$NPM_HINT
}DOCKTRINE_NPM_URL=$NPM_URL
DOCKTRINE_NPM_EMAIL=$NPM_EMAIL
DOCKTRINE_NPM_PASSWORD=$(env_quote "$NPM_PASSWORD")
# Optional: reuse an existing certificate (e.g. a wildcard) instead of
# requesting one per hostname. Its ID is in NPM's SSL Certificates page URL.
DOCKTRINE_NPM_CERTIFICATE_ID=

# Master key for encrypting secrets (64 hex chars: \`openssl rand -hex 32\`).
# If empty, Docktrine generates data/secret.key on first start. Either way,
# losing it means losing every stored secret.
DOCKTRINE_SECRET_KEY=
EOF
}

# npm_url_hint: a comment with the NPM admin URL Docktrine can use, when
# it shares NPM's network
npm_url_hint() {
	if [ -n "$PROXY_NETWORK" ] && [ "$PROXY_KIND" = "Nginx Proxy Manager" ] && [ -z "$NPM_URL" ]; then
		printf '# Nginx Proxy Manager on this machine: http://%s:81\n' "$PROXY_CONTAINER"
	fi
}

# Sharing one SSH connection per node makes the UI and deploys much faster
write_ssh_config() {
	cat <<'EOF'
# ssh settings for reaching nodes, written by the Docktrine installer.
# Docktrine opens an ssh connection for every Docker API call; sharing one
# connection per node makes the UI and deploys much faster.
Host *
  ControlMaster auto
  ControlPath /tmp/ssh-%C
  ControlPersist 10m
  ServerAliveInterval 30
EOF
}

write_files() {
	mkdir -p "$INSTALL_DIR"
	mkdir -p "$INSTALL_DIR/data" "$INSTALL_DIR/ssh"
	# data/ holds the database, the secrets key and the first API key
	chmod 700 "$INSTALL_DIR/data"
	# ssh/ may hold a private key of the owner's
	chmod 700 "$INSTALL_DIR/ssh"

	if [ -f "$INSTALL_DIR/docker-compose.yml" ]; then
		ok "Kept the existing $INSTALL_DIR/docker-compose.yml"
	else
		write_compose_file >"$INSTALL_DIR/docker-compose.yml"
		ok "Wrote $INSTALL_DIR/docker-compose.yml"
	fi

	if [ -f "$INSTALL_DIR/.env" ]; then
		ok "Kept the existing $INSTALL_DIR/.env"
	else
		(
			umask 077
			write_env_file >"$INSTALL_DIR/.env"
		)
		ok "Wrote $INSTALL_DIR/.env"
	fi

	if [ ! -e "$INSTALL_DIR/ssh/config" ] && [ -z "$(ls -A "$INSTALL_DIR/ssh" 2>/dev/null)" ]; then
		write_ssh_config >"$INSTALL_DIR/ssh/config"
	fi
}

# env_quote VALUE: VALUE as .env holds it: single quotes keep docker
# compose from expanding $ in it
env_quote() {
	[ -n "$1" ] && printf "'%s'" "$1"
}

# set_env KEY VALUE: set KEY in .env, adding it when missing
set_env() {
	local tmp
	tmp="$(mktemp "$INSTALL_DIR/.env.XXXXXX")"
	if grep -q "^[[:space:]]*$1=" "$INSTALL_DIR/.env"; then
		awk -v key="$1" -v value="$2" '
			$0 ~ "^[[:space:]]*" key "=" && !done { print key "=" value; done = 1; next }
			$0 ~ "^[[:space:]]*" key "=" { next }
			{ print }
		' "$INSTALL_DIR/.env" >"$tmp"
	else
		{
			cat "$INSTALL_DIR/.env"
			printf '%s=%s\n' "$1" "$2"
		} >"$tmp"
	fi
	chmod 600 "$tmp"
	mv "$tmp" "$INSTALL_DIR/.env"
}

# apply_npm_settings: write NPM settings chosen for an existing install
apply_npm_settings() {
	[ "$ACTION" != install ] && [ -n "$NPM_URL" ] && [ -n "$NPM_EMAIL" ] || return 0
	set_env DOCKTRINE_NPM_URL "$NPM_URL"
	set_env DOCKTRINE_NPM_EMAIL "$NPM_EMAIL"
	set_env DOCKTRINE_NPM_PASSWORD "$(env_quote "$NPM_PASSWORD")"
	[ -z "$LE_EMAIL" ] || set_env DOCKTRINE_LETSENCRYPT_EMAIL "$LE_EMAIL"
	ok "Set up Nginx Proxy Manager in $INSTALL_DIR/.env"
}

# npm_sign_in URL EMAIL PASSWORD: sign in to NPM from inside Docktrine's
# container, the way Docktrine will. Prints why it failed: "refused" when
# NPM turned the email or password down, else the error.
npm_sign_in() {
	local id body out
	id="$(container_id)"
	[ -n "$id" ] || { printf 'Docktrine isn'"'"'t running'; return 1; }
	body="$(printf '{"identity":"%s","secret":"%s"}' "$(json_escape "$2")" "$(json_escape "$3")")"
	out="$(docker exec "$id" wget -q -O - -T 10 --header 'Content-Type: application/json' \
		--post-data "$body" "$1/api/tokens" 2>&1)" || true
	case "$out" in
	*'"token"'*) return 0 ;;
	# NPM answers a wrong email or password with 400 or 401
	*"HTTP/1.1 400"* | *"HTTP/1.1 401"* | *"HTTP/1.1 403"*) printf 'refused' ;;
	*) printf '%s' "${out:-no answer}" ;;
	esac
	return 1
}

# check_npm: once Docktrine runs, check that it can sign in to NPM. In a
# terminal, a refused password is asked for again; otherwise it only warns:
# the rest of the install is fine.
check_npm() {
	local url email password why tries=0
	url="$(env_value DOCKTRINE_NPM_URL)"
	email="$(env_value DOCKTRINE_NPM_EMAIL)"
	password="$(env_value DOCKTRINE_NPM_PASSWORD)"
	[ -n "$url" ] || return 0
	while :; do
		if why="$(npm_sign_in "$url" "$email" "$password")"; then
			ok "Signed in to Nginx Proxy Manager at $url as $email"
			return 0
		fi
		tries=$((tries + 1))
		[ "$why" = refused ] && [ "$tries" -lt 3 ] && [ "$ASSUME_YES" -eq 0 ] && have_tty || break
		warn "Nginx Proxy Manager refused that email or password."
		email="$(ask "NPM user email" "$email")"
		password="$(ask_secret "NPM password for $email")"
		case "$password" in
		*"'"*) warn "That password contains a single quote, which .env can't hold as is."; break ;;
		esac
		set_env DOCKTRINE_NPM_EMAIL "$email"
		set_env DOCKTRINE_NPM_PASSWORD "$(env_quote "$password")"
		# Docktrine reads .env when it starts
		start || break
	done
	printf '\n'
	if [ "$why" = refused ]; then
		warn "Nginx Proxy Manager at $url refused $email's email or password."
		info "Fix DOCKTRINE_NPM_EMAIL and DOCKTRINE_NPM_PASSWORD in $INSTALL_DIR/.env, then: docker compose up -d"
	else
		warn "Docktrine couldn't reach Nginx Proxy Manager at $url: $why"
		info "Check DOCKTRINE_NPM_URL in $INSTALL_DIR/.env (it's reached from inside Docktrine's"
		info "container), then: docker compose up -d"
	fi
	info "Until then, app hostnames aren't set up in NPM."
}

json_escape() {
	printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'
}

# set_image IMAGE: point DOCKTRINE_IMAGE in .env at IMAGE
set_image() {
	local tmp
	tmp="$(mktemp "$INSTALL_DIR/.env.XXXXXX")"
	if grep -q '^[[:space:]]*DOCKTRINE_IMAGE=' "$INSTALL_DIR/.env"; then
		sed "s|^[[:space:]]*DOCKTRINE_IMAGE=.*|DOCKTRINE_IMAGE=$1|" "$INSTALL_DIR/.env" >"$tmp"
	else
		{
			cat "$INSTALL_DIR/.env"
			printf '\n# The Docktrine image, set by the installer\nDOCKTRINE_IMAGE=%s\n' "$1"
		} >"$tmp"
	fi
	chmod 600 "$tmp"
	mv "$tmp" "$INSTALL_DIR/.env"
}

# ---------------------------------------------------------------- run

# pull_image IMAGE: pull unless this machine already has it (release tags
# don't change)
pull_image() {
	if docker image inspect "$1" >/dev/null 2>&1; then
		ok "Image $1 is already here"
		return
	fi
	if ! run_logged "Pulling $1" docker pull "$1"; then
		tail -n 3 "$LOG_FILE" | sed 's/^/    /' >&2
		die "Couldn't pull $1." \
			"Check that this machine can reach $(printf '%s' "$1" | cut -d/ -f1) and that the release exists" \
			"(https://github.com/$GITHUB_REPO/releases). Docktrine was left as it was. Log: $LOG_FILE"
	fi
	ok "Pulled $1"
}

container_id() {
	compose ps -q docktrine 2>/dev/null | head -n 1
}

# wait_healthy: waits for Docktrine to answer its health check
wait_healthy() {
	local start=$SECONDS id state restarts
	while [ $((SECONDS - start)) -lt "$HEALTH_TIMEOUT" ]; do
		id="$(container_id)"
		if [ -n "$id" ]; then
			# Crashing at every start: waiting longer won't help
			restarts="$(docker inspect -f '{{.RestartCount}}' "$id" 2>/dev/null || echo 0)"
			[ "${restarts:-0}" -lt 3 ] || return 1
			state="$(docker inspect -f '{{.State.Status}}' "$id" 2>/dev/null || true)"
			case "$state" in
			exited | dead)
				# restart: unless-stopped brings it back; keep waiting a little,
				# the logs will say why
				;;
			running)
				if docker exec "$id" wget -q -O /dev/null "http://127.0.0.1:3000/healthz" >/dev/null 2>&1; then
					return 0
				fi
				;;
			esac
		fi
		sleep 2
	done
	return 1
}

show_logs() {
	printf '\n%sLast lines of the Docktrine log:%s\n' "$BOLD" "$RESET" >&2
	compose logs --tail 30 --no-color docktrine 2>&1 | sed 's/^/    /' >&2 || true
	local id state
	id="$(container_id)"
	if [ -n "$id" ]; then
		state="$(docker inspect -f '{{.State.Status}}, exit code {{.State.ExitCode}}, restarted {{.RestartCount}} times' "$id" 2>/dev/null || true)"
		[ -z "$state" ] || printf '\n  Container: %s\n' "$state" >&2
	fi
}

start() {
	if ! run_logged "Starting Docktrine" compose up -d; then
		tail -n 10 "$LOG_FILE" | sed 's/^/    /' >&2
		return 1
	fi
	run_logged "Waiting for Docktrine to become healthy" wait_healthy
}

install() {
	pull_image "$TARGET_IMAGE"
	write_files
	[ "$ROUTER" != lb ] || setup_firewall
	setup_wg_firewall
	if ! start; then
		show_logs
		die "Docktrine didn't become healthy." \
			"See the log above, and: cd $INSTALL_DIR && docker compose logs" \
			"Fix the cause (often a setting in $INSTALL_DIR/.env), then run this again."
	fi
	ok "Docktrine $TARGET_VERSION is running"
	if [ "$ROUTER" = lb ]; then
		if run_logged "Starting the load balancer" wait_lb; then
			ok "The load balancer is running on ports 80 and 443"
		else
			warn "The load balancer (docktrine-lb) didn't start. Docktrine retries every minute;"
			info "see: cd $INSTALL_DIR && docker compose logs docktrine | grep -i 'load balancer'"
		fi
	fi
	if [ -n "$WG_ENDPOINT" ]; then
		if run_logged "Turning on the WireGuard network" wait_wg; then
			ok "The WireGuard network is on: wg0 listens on UDP $WG_PORT"
		else
			warn "The WireGuard network isn't on yet. Docktrine tries again every minute;"
			info "see: cd $INSTALL_DIR && docker compose logs docktrine | grep -i wireguard"
		fi
	fi
}

keep() {
	[ -f "$INSTALL_DIR/docker-compose.yml" ] || write_files
	apply_npm_settings
	if [ -n "${KEEP_NOTE:-}" ]; then
		info "$KEEP_NOTE"
	fi
	if ! start; then
		show_logs
		die "Docktrine didn't become healthy." \
			"See the log above, and: cd $INSTALL_DIR && docker compose logs"
	fi
	ok "Docktrine ${CURRENT_VERSION:-($CURRENT_IMAGE)} is running"
}

# How many backups of data/ upgrades leave, the new one included
KEEP_BACKUPS=3

# human KB: as people read it
human() { awk -v k="$1" 'BEGIN { if (k >= 1048576) printf "%.1f GB", k / 1048576; else printf "%d MB", (k + 1023) / 1024 }'; }

# free_kb DIR: what's free there
free_kb() { df -Pk "$1" | awk 'NR == 2 { print $4 }'; }

# spare_backups: the upgrade backups that may go, oldest first. Never the
# newest, the one being restored, or the one a migration goes back to.
spare_backups() {
	local f held=""
	[ -z "$MDIR" ] || held="$(mget backup)"
	{ ls -1t "$INSTALL_DIR/backups/"data-*.tar.gz 2>/dev/null || true; } | tail -n +2 | tac | while IFS= read -r f; do
		[ "$f" = "${RESTORE:-}" ] || [ "$f" = "$held" ] || printf '%s\n' "$f"
	done
}

# room_for_backup: before Docktrine stops, removes old upgrade backups:
# those past KEEP_BACKUPS, and more of them when the disk needs it. Without
# enough room even so, removes none and dies.
room_for_backup() {
	local need free sum=0 count f size
	# data/ hardly compresses: the registry's layers already are. Restoring
	# puts another copy beside it first. And some room for what's running.
	need="$({ du -skc "$INSTALL_DIR/data" "$INSTALL_DIR/.env" 2>>"$LOG_FILE" || true; } | awk 'END { print $1 }')"
	[ -z "${RESTORE:-}" ] || need=$((need * 2))
	need=$((need + 204800))
	free="$(free_kb "$INSTALL_DIR/backups")"
	while IFS= read -r f; do
		[ -n "$f" ] || continue
		sum=$((sum + $(du -k "$f" | awk '{ print $1 }')))
	done <<<"$(spare_backups)"
	if [ $((free + sum)) -lt "$need" ]; then
		die "Not enough disk space to back up $INSTALL_DIR/data, so Docktrine wasn't upgraded." \
			"It needs $(human "$need") and $(human "$free") is free. Nothing was changed." \
			"Often the most to win: docker image prune -a (removes images nothing runs)."
	fi
	count="$({ ls -1 "$INSTALL_DIR/backups/"data-*.tar.gz 2>/dev/null || true; } | wc -l)"
	while IFS= read -r f; do
		[ -n "$f" ] || continue
		[ "$count" -ge "$KEEP_BACKUPS" ] || [ "$free" -lt "$need" ] || break
		size="$(du -k "$f" | awk '{ print $1 }')"
		rm -f "$f"
		info "Removed an old upgrade backup, $(basename "$f") ($(human "$size"))"
		count=$((count - 1))
		free=$((free + size))
	done <<<"$(spare_backups)"
}

# drop_old_images: before pulling, removes the images of Docktrine's earlier
# releases, but never the one running or the one to run. Only official ones,
# which can be pulled again. Without --force: Docker keeps what's in use.
drop_old_images() {
	local ref tag n=0
	while IFS= read -r ref; do
		case "${ref%:*}" in
		"$DEFAULT_IMAGE_REPO" | "$DEFAULT_IMAGE_REPO-lb" | "$DEFAULT_IMAGE_REPO-wg" | "$DEFAULT_IMAGE_REPO-dbtools") ;;
		*) continue ;;
		esac
		tag="${ref##*:}"
		is_release "$tag" || continue
		[ "$tag" != "$TARGET_VERSION" ] && [ "$tag" != "$(image_tag "$CURRENT_IMAGE")" ] || continue
		if docker rmi "$ref" >>"$LOG_FILE" 2>&1 </dev/null; then n=$((n + 1)); fi
	done <<<"$(docker images --format '{{.Repository}}:{{.Tag}}' 2>>"$LOG_FILE" || true)"
	if [ "$n" -gt 0 ]; then info "Removed $n images of earlier Docktrine releases"; fi
}

# How long people have between the news of an update and Docktrine stopping
NOTICE_SECONDS=60

# announce_stop OLD: before any upgrade stops Docktrine, has it tell everyone
# (a banner in the UI, and the alert channels) and gives them a minute. A
# release that can't tell anyone, or one that's down, isn't waited for.
announce_stop() {
	local dir="$INSTALL_DIR/$UPDATES_SUBDIR" i heard=0 stops start what
	[ "$UNATTENDED" -eq 1 ] || UPDATE_BY="by hand"
	stops=$(($(date +%s) + NOTICE_SECONDS))
	ANNOUNCED=1
	# Until upgrade ends. A migration has traps of its own
	STOPPING=0
	[ -n "$MDIR" ] || trap interrupted INT TERM
	write_status updating "Updating from $1 to $TARGET_VERSION ($UPDATE_BY)" "$1" "$(date -u -d "@$stops" +%Y-%m-%dT%H:%M:%SZ)"
	# Docktrine looks every 2 seconds, and writes what it announced
	for i in 1 2 3 4 5 6 7 8 9 10; do
		if grep -qxF "updating $STATUS_AT" "$dir/announced" 2>/dev/null; then heard=1; break; fi
		sleep 1
	done
	if [ "$heard" -eq 1 ]; then
		info "Told everyone that Docktrine is about to stop; it does in a minute"
		while [ "$(date +%s)" -lt "$stops" ]; do sleep 1; done
		# A deploy that began in that minute would be cut short
		start=$SECONDS
		while what="$(busy)"; [ -n "$what" ]; do
			if [ $((SECONDS - start)) -ge 600 ]; then
				[ "$UNATTENDED" -eq 0 ] || die "Docktrine was busy for 10 minutes ($what), so it wasn't updated. It tries again next time."
				warn "Docktrine is still busy ($what): going on"
				break
			fi
			sleep 5
		done
	fi
}

# interrupted: Ctrl+C or systemctl stop, once an upgrade was announced
interrupted() {
	trap '' INT TERM
	[ "$STOPPING" -eq 1 ] || die "The update was stopped before it changed anything."
	die "The update was interrupted while Docktrine was stopped for it." \
		"If it isn't running: cd $INSTALL_DIR && docker compose up -d"
}

upgrade() {
	[ -f "$INSTALL_DIR/docker-compose.yml" ] || write_files
	# Earlier releases left it open to other users
	[ ! -d "$INSTALL_DIR/ssh" ] || chmod 700 "$INSTALL_DIR/ssh"
	# Pull first: if that fails, nothing has changed
	drop_old_images
	pull_image "$TARGET_IMAGE"

	local old="${CURRENT_VERSION:-$(image_tag "$CURRENT_IMAGE")}"
	old="${old:-unknown}"
	BACKUP="$INSTALL_DIR/backups/data-$old-$(date +%Y%m%d-%H%M%S).tar.gz"
	mkdir -p "$INSTALL_DIR/backups"
	chmod 700 "$INSTALL_DIR/backups"
	room_for_backup
	announce_stop "$old"
	STOPPING=1

	# Stopped, so the SQLite database is copied in a consistent state
	run_logged "Stopping Docktrine for the backup" compose stop ||
		die "Couldn't stop Docktrine to back it up. Nothing was changed." "Log: $LOG_FILE"
	if ! run_logged "Backing up data/ and .env" tar -C "$INSTALL_DIR" -czf "$BACKUP" data .env; then
		rm -f "$BACKUP"
		compose start >>"$LOG_FILE" 2>&1 || true
		die "Couldn't back up $INSTALL_DIR/data, so Docktrine wasn't upgraded." \
			"It's running $old again. Is the disk full? Log: $LOG_FILE"
	fi
	chmod 600 "$BACKUP"
	ok "Backed up data/ and .env to $BACKUP"
	[ -z "$MDIR" ] || mset backup "$BACKUP"

	if [ -n "${RESTORE:-}" ]; then
		# Only data/: .env keeps any settings changed since
		if ! run_logged "Restoring data/ from $RESTORE" restore_data "$RESTORE"; then
			rollback_help
			die "Couldn't restore $RESTORE. Log: $LOG_FILE"
		fi
		ok "Restored data/ from $RESTORE"
	fi

	set_image "$TARGET_IMAGE"
	apply_npm_settings
	[ "$ACTION" != downgrade ] || forget_lb_config
	if ! start; then
		show_logs
		if [ "$UNATTENDED" -eq 1 ]; then
			roll_back
		fi
		rollback_help
		die "Docktrine $TARGET_VERSION didn't become healthy." \
			"Roll back as shown above, or fix the cause and run: cd $INSTALL_DIR && docker compose up -d"
	fi
	if [ "$ACTION" = downgrade ]; then
		ok "Docktrine is back on $TARGET_VERSION"
	else
		ok "Upgraded Docktrine to $TARGET_VERSION"
	fi
	if [ "$UNATTENDED" -eq 1 ] || [ "$ANNOUNCED" -eq 1 ]; then
		write_status updated "Updated from $old to $TARGET_VERSION ($UPDATE_BY)" "$TARGET_VERSION"
	fi
	[ -n "$MDIR" ] || trap - INT TERM
}

# restore_data BACKUP: replace data/ with the one in BACKUP
restore_data() {
	tar -tzf "$1" data/ >/dev/null || return 1
	rm -rf "$INSTALL_DIR/data.restoring"
	mkdir "$INSTALL_DIR/data.restoring"
	tar -C "$INSTALL_DIR/data.restoring" -xzf "$1" data || return 1
	rm -rf "$INSTALL_DIR/data"
	mv "$INSTALL_DIR/data.restoring/data" "$INSTALL_DIR/data"
	rmdir "$INSTALL_DIR/data.restoring"
}

# LB_FORGET: run in the docktrine-lb image, removes the config saved in its
# data volume when an older image can't load it (it counts each route's
# traffic, or a route has backup backends). That image would fail on it at
# every start, so Docktrine couldn't give it another one. Without it, it
# starts empty and Docktrine loads its routes within seconds.
LB_FORGET='f=/data/config/caddy/autosave.json; ! grep -Eq "docktrine_(traffic|tiers)" $f 2>/dev/null || rm -f $f'

# forget_lb_config: before an older release starts, with Docktrine stopped.
# The load balancer itself goes on serving until it's replaced.
forget_lb_config() {
	local image
	image="$(docker inspect -f '{{.Config.Image}}' docktrine-lb 2>/dev/null)" || return 0
	docker run --rm --network none --cap-drop ALL --security-opt no-new-privileges --read-only \
		-v docktrine-lb-data:/data --entrypoint sh "$image" -c "$LB_FORGET" >>"$LOG_FILE" 2>&1 ||
		warn "Couldn't check the load balancer's saved config; see docs/operations.md if it doesn't start."
}

rollback_help() {
	printf '\n%sTo go back to %s:%s\n' "$BOLD" "${CURRENT_VERSION:-$CURRENT_IMAGE}" "$RESET" >&2
	printf '  The new release may already have changed the database, and a release refuses\n' >&2
	printf '  a database a newer one has opened, so restore the backup too:\n\n' >&2
	printf '    cd %s\n' "$INSTALL_DIR" >&2
	printf '    docker compose down\n' >&2
	if docker inspect docktrine-lb >/dev/null 2>&1; then
		printf '    docker exec docktrine-lb rm -f /data/config/caddy/autosave.json\n' >&2
	fi
	printf '    mv data data.failed-%s\n' "$TARGET_VERSION" >&2
	printf '    tar -xzf %s   # data/ and .env, with DOCKTRINE_IMAGE=%s\n' "$BACKUP" "$CURRENT_IMAGE" >&2
	printf '    docker compose up -d\n' >&2
}

# ---------------------------------------------------------------- updates
#
# Automatic updates run this script on the host, never inside Docktrine:
#
#   docktrine-update.timer    nightly around 04:00, when turned on
#   docktrine-update.path     at once when data/updates/request appears,
#                             which the "Update now" button in Docktrine
#                             writes
#   docktrine-update.service  install.sh --auto
#
# --auto picks the newest release with the running major version (patch
# and minor releases), waits while a deploy or backup runs, then runs that
# release's own install.sh with --upgrade --unattended. That backs up data/
# first, as any upgrade, and rolls back by itself if the new release
# doesn't become healthy. Docktrine reads data/updates/status.json and
# settings.json to show what happened and what's set.

UPDATES_SUBDIR="data/updates"

# ask_auto_update: settles AUTO_UPDATE (true or false): the flag, else
# what .env says, else asks; without a terminal and -y, leaves it off
ask_auto_update() {
	[ -z "$AUTO_UPDATE" ] || return 0
	local saved
	saved="$(env_value DOCKTRINE_AUTO_UPDATE)"
	case "$saved" in
	true | false) AUTO_UPDATE="$saved"; return 0 ;;
	esac
	if [ "$ASSUME_YES" -eq 1 ]; then
		AUTO_UPDATE=true
		return 0
	fi
	if ! have_tty; then
		AUTO_UPDATE=false
		return 0
	fi
	printf '\nDocktrine can install its own patch and minor releases every night around\n'
	printf '04:00, after backing up data/, and roll back by itself if one fails. New major\n'
	printf 'releases always wait for you. Admins can also update from the web UI.\n'
	if confirm "Turn on automatic updates?"; then
		AUTO_UPDATE=true
	else
		AUTO_UPDATE=false
	fi
}

has_systemd() {
	command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]
}

# install_updater: saves this script as <dir>/install.sh and sets up the
# units that run it (or cron lines without systemd)
install_updater() {
	[ -f "$INSTALL_DIR/.env" ] || return 0
	[ -n "$AUTO_UPDATE" ] || ask_auto_update
	set_env DOCKTRINE_AUTO_UPDATE "$AUTO_UPDATE"
	save_updater || {
		warn "Couldn't save the updater to $INSTALL_DIR/install.sh, so updates won't run by themselves."
		return 0
	}

	local manager=none
	if has_systemd; then
		manager=systemd
		cat >/etc/systemd/system/docktrine-update.service <<EOF
[Unit]
Description=Update Docktrine
After=docker.service network-online.target
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=/bin/bash $INSTALL_DIR/install.sh --auto --dir $INSTALL_DIR
EOF
		cat >/etc/systemd/system/docktrine-update.timer <<'EOF'
[Unit]
Description=Update Docktrine every night

[Timer]
OnCalendar=*-*-* 04:00
RandomizedDelaySec=30m
Persistent=true

[Install]
WantedBy=timers.target
EOF
		cat >/etc/systemd/system/docktrine-update.path <<EOF
[Unit]
Description=Update Docktrine when asked from the web UI

[Path]
PathExists=$INSTALL_DIR/$UPDATES_SUBDIR/request
Unit=docktrine-update.service

[Install]
WantedBy=paths.target
EOF
		systemctl daemon-reload >>"$LOG_FILE" 2>&1 || true
		systemctl enable --now docktrine-update.path >>"$LOG_FILE" 2>&1 || true
		if [ "$AUTO_UPDATE" = true ]; then
			systemctl enable --now docktrine-update.timer >>"$LOG_FILE" 2>&1 || true
		else
			systemctl disable --now docktrine-update.timer >>"$LOG_FILE" 2>&1 || true
		fi
	elif [ -d /etc/cron.d ]; then
		manager=cron
		{
			printf '# Written by the Docktrine installer\n'
			printf 'SHELL=/bin/bash\n'
			if [ "$AUTO_UPDATE" = true ]; then
				printf '%s 4 * * * root /bin/bash %s/install.sh --auto --dir %s >/dev/null 2>&1\n' "$((RANDOM % 30))" "$INSTALL_DIR" "$INSTALL_DIR"
			fi
			printf '* * * * * root [ -f %s/%s/request ] && /bin/bash %s/install.sh --auto --dir %s >/dev/null 2>&1\n' \
				"$INSTALL_DIR" "$UPDATES_SUBDIR" "$INSTALL_DIR" "$INSTALL_DIR"
		} >/etc/cron.d/docktrine-update
		chmod 644 /etc/cron.d/docktrine-update
	else
		warn "No systemd or cron here, so updates won't run by themselves."
		info "Run $INSTALL_DIR/install.sh --auto --dir $INSTALL_DIR on a schedule to update."
	fi

	mkdir -p "$INSTALL_DIR/$UPDATES_SUBDIR"
	write_settings "$AUTO_UPDATE" "$manager"
}

# write_settings ENABLED MANAGER: what's set, for Docktrine to show
write_settings() {
	printf '{"enabled":%s,"policy":"minor","schedule":"%s","manager":"%s"}\n' \
		"$1" "$(json_escape "$(update_schedule "$2")")" "$2" >"$INSTALL_DIR/$UPDATES_SUBDIR/settings.json"
}

# refresh_schedule: writes the settings again, as the timer may have been
# changed since the installer ran
refresh_schedule() {
	local file="$INSTALL_DIR/$UPDATES_SUBDIR/settings.json" enabled manager
	[ -f "$file" ] || return 0
	enabled="$(sed -n 's/.*"enabled":\(true\|false\).*/\1/p' "$file")"
	manager="$(sed -n 's/.*"manager":"\([a-z]*\)".*/\1/p' "$file")"
	[ -z "$enabled" ] || [ -z "$manager" ] || write_settings "$enabled" "$manager"
}

# update_schedule MANAGER: when nightly updates run, for the UI: the timer's
# own time, also when a drop-in changed it, with its time zone. Anything but
# one time a day is shown as systemd writes it.
update_schedule() {
	local at="" zone calendar=""
	zone="$(date +%Z)"
	if [ "$1" = systemd ]; then
		calendar="$(systemctl show docktrine-update.timer -p TimersCalendar 2>/dev/null |
			sed -n 's/.*OnCalendar=\(.*\) ; next_elapse=.*/\1/p' | paste -sd ';' - | sed 's/;/; /g')" || true
		at="$(printf '%s\n' "$calendar" |
			sed -n 's/^\*-\*-\* \([0-9][0-9]:[0-9][0-9]\)\(:00\)\{0,1\}\( [A-Za-z_/+0-9-]*\)\{0,1\}$/\1\3/p')"
		if [ -n "$calendar" ] && [ -z "$at" ]; then
			printf 'on the schedule %s' "$calendar"
			return 0
		fi
	fi
	case "$at" in
	"") printf 'nightly around 04:00 %s' "$zone" ;;
	*" "*) printf 'nightly around %s' "$at" ;;
	*) printf 'nightly around %s %s' "$at" "$zone" ;;
	esac
}

# save_updater: <dir>/install.sh becomes this release's installer. Piped
# into bash there's no file to copy, so it comes from the release.
save_updater() {
	local dest="$INSTALL_DIR/install.sh" tmp
	tmp="$(mktemp "$INSTALL_DIR/.install.sh.XXXXXX")"
	if [ -f "$0" ] && grep -q '^# Docktrine server installer' "$0" 2>/dev/null; then
		cp "$0" "$tmp"
	else
		local version="${TARGET_VERSION:-$CURRENT_VERSION}"
		[ -n "$version" ] || { rm -f "$tmp"; return 1; }
		curl -fsSL --connect-timeout 15 --max-time 120 -o "$tmp" \
			"https://github.com/$GITHUB_REPO/releases/download/$version/install.sh" 2>>"$LOG_FILE" || { rm -f "$tmp"; return 1; }
	fi
	if ! bash -n "$tmp" 2>/dev/null || ! grep -q '^# Docktrine server installer' "$tmp"; then
		rm -f "$tmp"
		return 1
	fi
	chmod 700 "$tmp"
	mv "$tmp" "$dest"
}

# write_status OUTCOME MESSAGE [VERSION] [STOPS_AT]: what the last update run did, for
# Docktrine to show. Outcomes: current, waiting, updating, updated, failed,
# rolled_back.
write_status() {
	local dir="$INSTALL_DIR/$UPDATES_SUBDIR" tmp
	STATUS_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	mkdir -p "$dir" 2>/dev/null || return 0
	tmp="$(mktemp "$dir/.status.XXXXXX" 2>/dev/null)" || return 0
	printf '{"at":"%s","outcome":"%s","message":"%s","version":"%s","by":"%s"%s}\n' \
		"$STATUS_AT" "$1" "$(json_escape "$2")" "${3:-}" "$(json_escape "$UPDATE_BY")" "${4:+,\"stops_at\":\"$4\"}" >"$tmp"
	chmod 644 "$tmp"
	mv "$tmp" "$dir/status.json"
}

# releases: every release tag on GitHub, newest first, from the releases
# feed (not rate limited like the API). The feed also has releases that
# aren't Docktrine's versions (patches-<date>): skipped, wherever they are.
releases() {
	curl -fsSL --connect-timeout 15 --max-time 60 "https://github.com/$GITHUB_REPO/releases.atom" |
		grep -o '/releases/tag/[^"<]*' | sed 's|.*/releases/tag/||' | while read -r tag; do
		# Not "is_release && printf": with such a tag last, the loop would
		# fail, and with pipefail the whole list
		if is_release "$tag"; then printf '%s\n' "$tag"; fi
	done
}

# due_release CURRENT: the newest release with CURRENT's major version, not
# a pre-release, if it's newer than CURRENT
due_release() {
	local current="$1" major best="" tag
	major="${current#v}"
	major="${major%%.*}"
	while read -r tag; do
		case "$tag" in *-*) continue ;; esac
		local m="${tag#v}"
		[ "${m%%.*}" = "$major" ] || continue
		if [ -z "$best" ] || version_lt "$best" "$tag"; then
			best="$tag"
		fi
	done
	if [ -n "$best" ] && version_lt "$current" "$best"; then
		printf '%s' "$best"
	fi
}

# busy: what Docktrine is in the middle of (deploys, backups), empty when
# nothing; a restart would cut those short
busy() {
	docker exec docktrine /app/docktrine-api busy 2>/dev/null | sed -n 's/^busy: //p' | paste -sd ';' - | sed 's/;/; /g' || true
}

# auto_update: --auto, from the timer, the path unit or cron
auto_update() {
	local lock=/run/docktrine-update.lock
	[ -w /run ] || lock=/tmp/docktrine-update.lock
	exec 9>"$lock"
	if command -v flock >/dev/null 2>&1 && ! flock -n 9; then
		echo "Another Docktrine update is running."
		return 0
	fi
	detect_install
	[ "$INSTALLED" -eq 1 ] || die "There's no Docktrine install in $INSTALL_DIR."
	refresh_schedule

	local request="$INSTALL_DIR/$UPDATES_SUBDIR/request" requested=0
	if [ -f "$request" ]; then
		requested=1
		local who
		who="$(head -c 200 "$request" | tr -cd '[:alnum:] ._@()-')"
		UPDATE_BY="${who:-someone} from the web UI"
		rm -f "$request"
	fi
	if [ "$requested" -eq 0 ] && [ "$(env_value DOCKTRINE_AUTO_UPDATE)" != true ]; then
		return 0
	fi
	if [ -z "$CURRENT_VERSION" ]; then
		write_status failed "Can't tell which release runs ($CURRENT_IMAGE), so there's nothing to update from. Upgrade once with the installer."
		return 1
	fi

	local list target
	if ! list="$(releases)" || [ -z "$list" ]; then
		write_status failed "Couldn't read the releases from github.com." "$CURRENT_VERSION"
		return 1
	fi
	target="$(due_release "$CURRENT_VERSION" <<<"$list")"
	if [ -z "$target" ]; then
		write_status current "$CURRENT_VERSION is the newest $(printf '%s' "${CURRENT_VERSION%%.*}").x release." "$CURRENT_VERSION"
		return 0
	fi

	# A restart would cut a deploy or backup short: wait for it, an hour at most
	local start=$SECONDS what
	while what="$(busy)"; [ -n "$what" ]; do
		if [ $((SECONDS - start)) -ge 3600 ]; then
			write_status failed "$target is due, but Docktrine was busy for an hour ($what). It tries again next time." "$CURRENT_VERSION"
			return 1
		fi
		write_status waiting "$target is due; waiting for: $what" "$CURRENT_VERSION"
		sleep 60
	done

	write_status updating "Updating from $CURRENT_VERSION to $target" "$CURRENT_VERSION"
	local script
	script="$(mktemp /tmp/docktrine-install.XXXXXX)"
	if ! curl -fsSL --connect-timeout 15 --max-time 120 -o "$script" \
		"https://github.com/$GITHUB_REPO/releases/download/$target/install.sh" ||
		! bash -n "$script" || ! grep -q "^DOCKTRINE_VERSION=\"$target\"" "$script"; then
		rm -f "$script"
		write_status failed "Couldn't download the installer of $target." "$CURRENT_VERSION"
		return 1
	fi
	# The new release's installer does the upgrade, as a manual one would
	local status=0
	bash "$script" --upgrade "$target" --dir "$INSTALL_DIR" --unattended --by "$UPDATE_BY" || status=$?
	rm -f "$script"
	return "$status"
}

# roll_back: --unattended, after the new release failed to become healthy:
# back to the backup taken before it, data/ and .env both
roll_back() {
	if [ -n "$MDIR" ]; then
		# A migration: a killed rollback is finished by the next run
		put_back_docktrine || die "$TARGET_VERSION didn't become healthy, and going back failed too. Your sites are still on NPM." "Restore $BACKUP by hand."
		write_status rolled_back "$TARGET_VERSION didn't become healthy, so Docktrine went back to ${CURRENT_VERSION:-$CURRENT_IMAGE}." "${CURRENT_VERSION:-}"
		UNATTENDED=0 ANNOUNCED=0 die "Docktrine $TARGET_VERSION didn't become healthy, so it's back on ${CURRENT_VERSION:-$CURRENT_IMAGE}." "Your sites were on NPM all along."
	fi
	warn "Rolling back to ${CURRENT_VERSION:-$CURRENT_IMAGE}"
	compose down >>"$LOG_FILE" 2>&1 || true
	forget_lb_config
	local failed="$INSTALL_DIR/data.failed-$TARGET_VERSION-$(date +%Y%m%d-%H%M%S)"
	if mv "$INSTALL_DIR/data" "$failed" && tar -C "$INSTALL_DIR" -xzf "$BACKUP" data .env && start; then
		write_status rolled_back "$TARGET_VERSION didn't become healthy, so Docktrine went back to ${CURRENT_VERSION:-$CURRENT_IMAGE}. Its data is in $failed." "${CURRENT_VERSION:-}"
		UNATTENDED=0 ANNOUNCED=0 die "$TARGET_VERSION didn't become healthy; rolled back to ${CURRENT_VERSION:-$CURRENT_IMAGE}."
	fi
	write_status failed "$TARGET_VERSION didn't become healthy, and rolling back failed too. Restore $BACKUP by hand." "$TARGET_VERSION"
}

# ---------------------------------------------------------------- summary

finish() {
	local url listen port key_file="$INSTALL_DIR/data/initial-api-key"
	url="$(env_value DOCKTRINE_URL)"
	listen="$(env_value DOCKTRINE_LISTEN)"
	listen="${listen:-127.0.0.1:$DEFAULT_PORT}"
	port="${listen##*:}"

	printf '\n%s%s✓ Docktrine is running in %s%s\n\n' "$GREEN" "$BOLD" "$INSTALL_DIR" "$RESET"
	if [ -n "$url" ]; then
		printf '  URL:     %s%s%s\n' "$CYAN" "$url" "$RESET"
	fi
	case "$listen" in
	127.* | localhost:*) printf '  Local:   http://127.0.0.1:%s (this machine only)\n' "$port" ;;
	*:*) printf '  Local:   http://%s\n' "$listen" ;;
	*) printf '  Local:   http://<this machine>:%s\n' "$port" ;;
	esac

	if [ -s "$key_file" ]; then
		printf '\n%sYour first API key:%s\n\n' "$BOLD" "$RESET"
		printf '    %s%s%s\n\n' "$BOLD" "$(head -n 1 "$key_file")" "$RESET"
		printf '  Save it in a password manager, then delete the file it came from:\n'
		printf '    sudo rm %s\n' "$key_file"
	fi

	if [ "$ACTION" = install ]; then
		if [ "$ROUTER" = lb ]; then
			lb_help "$url"
		else
			proxy_help "$listen" "$port" "$url"
		fi
		[ -z "$WG_PORT" ] || wg_help
		if [ -z "$url" ]; then
			printf '\n'
			warn "Set DOCKTRINE_URL in $INSTALL_DIR/.env to the address people will use, then run"
			info "cd $INSTALL_DIR && docker compose up -d"
		fi
	fi

	proxy_hint
	if [ -z "$(env_value DOCKTRINE_NPM_URL)" ] && [ "$(env_value DOCKTRINE_ROUTER)" != lb ] && [ -n "$(npm_container)" ]; then
		printf '\n'
		warn "Nginx Proxy Manager runs here, but Docktrine isn't set up to use it, so app"
		info "hostnames won't get proxy hosts. Run this installer again with --with-npm to set"
		info "it up, or move to Docktrine's load balancer from the Routes page."
	fi
	if [ "$ACTION" != install ] &&
		{ ! grep -q 'docker\.sock' "$INSTALL_DIR/docker-compose.yml" || ! grep -q 'docktrine-lb-admin' "$INSTALL_DIR/docker-compose.yml"; } 2>/dev/null; then
		printf '\n'
		if [ -n "$(npm_container)" ]; then
			info "Docktrine now has its own load balancer. To move from NPM to it, see what would"
			info "happen first, with --migrate-npm --check; nothing changes until you ask."
		fi
		info "Docktrine's load balancer and private network are off, and need two mounts in"
		info "docker-compose.yml before they can be turned on:"
		info "https://github.com/$GITHUB_REPO/blob/main/docs/migrating.md"
	fi
	if [ "$ACTION" != install ] && ! grep -q 'cap_drop' "$INSTALL_DIR/docker-compose.yml" 2>/dev/null; then
		printf '\n'
		info "New installs limit what Docktrine's own container may do. For the lines to add to"
		info "docker-compose.yml, see \"What Docktrine's container may do\" in"
		info "https://github.com/$GITHUB_REPO/blob/main/deploy/README.md"
	fi

	local site="${url:-http://127.0.0.1:$port}"
	printf '\n%sNext steps%s\n' "$BOLD" "$RESET"
	printf '  1. Open %s and sign in with the API key.\n' "$site"
	printf '  2. Invite yourself under Access → People, as admin everywhere, and choose a password.\n'
	printf '  3. Install the CLI on your machine:\n'
	printf '       curl -fsSL %s/cli.sh | sh\n' "${url:-https://docktrine.example.com}"
	printf '  4. Add nodes: Nodes → Add node gives a command to run on each one.\n'
	if [ -z "$(env_value DOCKTRINE_REGISTRY)" ]; then
		printf '  5. Push your images to the built-in registry: docktrine registry login, then\n'
		printf '       docker push %s/<app>:<tag>   (docktrine deploy does both for you)\n' "$(url_host "${url:-https://docktrine.example.com}")"
	fi

	printf '\n%sManaging it%s\n' "$BOLD" "$RESET"
	info "cd $INSTALL_DIR"
	info "docker compose logs -f          # follow the log"
	info "docker compose down             # stop Docktrine"
	local dir_arg=""
	[ "$INSTALL_DIR" = "$DEFAULT_DIR" ] || dir_arg=" --dir $INSTALL_DIR"
	if [ "$(env_value DOCKTRINE_AUTO_UPDATE)" = true ]; then
		info "Updates: patch and minor releases install every night; see systemctl list-timers docktrine-update"
	else
		info "Updates: off. Turn them on with --auto-update, or upgrade by hand:"
	fi
	info "Upgrade (backs up data/ first):"
	info "  curl -fsSL $INSTALLER_URL | sudo bash -s -- --upgrade$dir_arg"
	info "Back up data/ and .env: they hold the database and the secrets key."
	info "To remove Docktrine: docker compose down, then delete $INSTALL_DIR"
	info "(that deletes the database and every stored secret)."
	printf '\n'
}

# lb_help URL: what the load balancer needs to serve Docktrine and the apps
lb_help() {
	local host
	host="$(url_host "${1:-https://docktrine.example.com}")"
	printf '\n%sThe load balancer%s\n' "$BOLD" "$RESET"
	printf '  docktrine-lb serves ports 80 and 443 here. Point the DNS of %s,\n' "$host"
	printf '  and of your apps'"'"' hostnames, at this machine: each gets a certificate from\n'
	printf '  Let'"'"'s Encrypt on its first visit. Routes and certificates are on the Routes\n'
	printf '  page; docktrine lb status (on this machine) shows the load balancer itself.\n'
	if [ -z "$FIREWALL" ]; then
		printf '  If a firewall in front of this machine filters traffic, open TCP 80 and 443\n'
		printf '  and UDP 443 in it.\n'
	fi
}

# wg_help: the WireGuard network, after --wireguard or --wireguard-endpoint
wg_help() {
	local port_arg=""
	[ "$WG_PORT" = 51820 ] || port_arg=" --port $WG_PORT"
	printf '\n%sThe private network%s\n' "$BOLD" "$RESET"
	if [ -n "$WG_ENDPOINT" ]; then
		printf '  Point %s at this machine, if it doesn'"'"'t yet: nodes dial in to it.\n' "$WG_ENDPOINT"
		printf '  New nodes join over it by default (Nodes → Add node); move existing ones\n'
		printf '  with docktrine network join <node>. See it with docktrine network status.\n'
		if [ -z "$FIREWALL" ]; then
			printf '  If a firewall in front of this machine filters traffic, open UDP %s in it.\n' "$WG_PORT"
		fi
		return 0
	fi
	printf '  Point a DNS name (e.g. wg.example.com) at this machine, then turn it on:\n'
	printf '    docktrine network enable --endpoint wg.example.com%s\n' "$port_arg"
	if [ -z "$FIREWALL" ]; then
		printf '  If a firewall in front of this machine filters traffic, open UDP %s in it.\n' "$WG_PORT"
	fi
}

# proxy_help LISTEN PORT URL: where a reverse proxy should forward to
proxy_help() {
	local listen="$1" port="$2" url="$3" target
	if [ -n "$PROXY_NETWORK" ]; then
		target="http://docktrine:3000"
	else
		case "$listen" in
		127.* | localhost:*) target="http://127.0.0.1:$port" ;;
		*:*) target="http://$listen" ;;
		*) return 0 ;;
		esac
	fi

	printf '\n%sPut it behind a reverse proxy with TLS%s\n' "$BOLD" "$RESET"
	if [ -n "$PROXY_NETWORK" ]; then
		printf '  Docktrine joined %s'"'"'s network, %s. In %s, forward\n' "$PROXY_KIND" "$PROXY_NETWORK" "$PROXY_KIND"
		printf '  %s to %s%s%s' "$(url_host "${url:-https://docktrine.example.com}")" "$BOLD" "$target" "$RESET"
	else
		printf '  Point your reverse proxy at %s%s%s' "$BOLD" "$target" "$RESET"
	fi
	if [ "$PROXY_KIND" = "Nginx Proxy Manager" ] || [ -z "$PROXY_KIND" ]; then
		printf ', with SSL and Websockets\n  Support on (NPM leaves it off; the browser console needs it).\n'
	else
		printf '.\n'
	fi
	if [ -z "$PROXY_NETWORK" ]; then
		case "$listen" in
		127.* | localhost:*)
			printf '  That only works for a proxy on this machine'"'"'s own network. For one in Docker,\n'
			printf '  add Docktrine to its network: see the networks section of docker-compose.yml.\n'
			;;
		esac
	fi
	printf '  Log streaming needs response buffering off; Docktrine already sends\n'
	printf '  X-Accel-Buffering: no for Nginx.\n'
	if [ "$PROXY_KIND" = "Nginx Proxy Manager" ] || [ -z "$PROXY_KIND" ]; then
		printf '  For pushing images to the built-in registry, layers can be any size: in the\n'
		printf '  proxy host'"'"'s Advanced tab (or your Nginx server block), add\n'
		printf '%s' "$BOLD"
		printf '    client_max_body_size 0;\n'
		printf '    proxy_request_buffering off;\n'
		printf '    proxy_read_timeout 900s;\n'
		printf '    proxy_send_timeout 900s;\n'
		printf '%s' "$RESET"
	fi
	printf '  Behind Cloudflare'"'"'s proxy (orange cloud), uploads are capped at 100 MB, so\n'
	printf '  large image pushes fail: see docs/server.md#built-in-registry.\n'
}

# proxy_hint: on a re-run, a reverse proxy in Docker that can't reach
# Docktrine
proxy_hint() {
	[ "$ACTION" != install ] && [ "$PROXY_DETECT" -eq 1 ] || return 0
	detect_proxy
	[ -n "$PROXY_CONTAINER" ] && [ -n "$PROXY_NETWORKS" ] || return 0
	local listen net
	listen="$(env_value DOCKTRINE_LISTEN)"
	case "${listen:-127.0.0.1}" in
	127.* | localhost:*) ;;
	*) return 0 ;;
	esac
	for net in $PROXY_NETWORKS; do
		case " $(docker network inspect -f '{{range .Containers}}{{.Name}} {{end}}' "$net" 2>/dev/null || true) " in
		*" docktrine "*) return 0 ;;
		esac
	done
	local own=""
	for net in $PROXY_NETWORKS; do
		[ "$net" = bridge ] || { own="$net"; break; }
	done
	printf '\n'
	warn "$PROXY_KIND runs in Docker ($PROXY_CONTAINER), and can't reach Docktrine on ${listen:-127.0.0.1:3000}."
	if [ -n "$own" ]; then
		info "Add Docktrine to its network, $own: uncomment the networks section of"
		info "$INSTALL_DIR/docker-compose.yml with name: $own, run docker compose up -d there,"
		info "and forward to http://docktrine:3000."
	else
		info "It's on Docker's default bridge, so set DOCKTRINE_LISTEN=$(bridge_gateway):3000 in"
		info "$INSTALL_DIR/.env, run docker compose up -d there, and forward to http://$(bridge_gateway):3000."
	fi
}

url_host() {
	local host="${1#*://}"
	printf '%s' "${host%%/*}"
}

# ---------------------------------------------------------------- moving off NPM
#
# --migrate-npm moves a gateway from Nginx Proxy Manager to Docktrine's load
# balancer, as docs/migrating.md does by hand: check, switch over (NPM moves
# to loopback ports behind the load balancer), then hostnames one by one.
# What reads NPM, edits compose files and compares answers is in the
# Docktrine image (docktrine-api migrate-npm, internal/npmmove); this half
# does what needs the host.
#
# <dir>/migrate-npm keeps what a later run needs: the backups, how every
# hostname answered before, and `state`. state's "stage" says what's being
# done, and is written before doing it, so a run that was killed is repaired
# by the next (mrepair):
#
#   upgrading   Docktrine is being upgraded
#   restoring   its backup is being put back
#   mounts      its compose file is being changed
#   switching   NPM and the load balancer are trading ports
#   behind      NPM is behind the load balancer; hostnames can move
#   undoing     a way back is under way
#   retiring    NPM is being retired
#   retired     NPM is stopped
#
# No stage: NPM has ports 80 and 443, as before.

MIGRATE_DOCS="https://github.com/$GITHUB_REPO/blob/main/docs/migrating.md"
HELPER_NAME="docktrine-migrate-npm"

# mget KEY / mset KEY VALUE: the migration's state
mget() {
	[ -f "$MDIR/state" ] || return 0
	sed -n "s/^$1=//p" "$MDIR/state" | tail -n 1
}

mset() {
	local tmp="$MDIR/.state.tmp"
	{
		[ ! -f "$MDIR/state" ] || grep -v "^$1=" "$MDIR/state" || true
		printf '%s=%s\n' "$1" "$2"
	} >"$tmp"
	mv "$tmp" "$MDIR/state"
}

# stage NAME: no-op outside a migration, so upgrade can call it
stage() {
	[ -z "${MDIR:-}" ] || [ "${MCHECK:-0}" -eq 1 ] || mset stage "$1"
}

fact() { sed -n "s/^$1=//p" "$MDIR/facts" 2>/dev/null; }

sha() { sha256sum "$1" 2>/dev/null | cut -d' ' -f1; }

# mconfirm QUESTION: like confirm, but with no terminal the answer is no
mconfirm() {
	[ "$ASSUME_YES" -eq 1 ] || have_tty || return 1
	confirm "$1"
}

# container_env NAME: a setting as Docktrine's container has it
container_env() {
	docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' docktrine 2>/dev/null | sed -n "s/^$1=//p" | tail -n 1
}

# helper NETWORK STEP ARGS...: runs a step of docktrine-api migrate-npm in a
# container of its own. Settings go by name, so no password is in a process
# list.
helper() {
	local network="$1"
	shift
	(
		set -- "$HELPER_IMAGE" migrate-npm "$@"
		local name value
		for name in DOCKTRINE_NPM_URL DOCKTRINE_NPM_EMAIL DOCKTRINE_NPM_PASSWORD DOCKTRINE_LETSENCRYPT_EMAIL \
			DOCKTRINE_URL DOCKTRINE_REGISTRY_HOST DOCKTRINE_PUBLIC_IP DOCKTRINE_GATEWAY_IPS DOCKTRINE_LISTEN \
			DOCKTRINE_LB_IMAGE DOCKTRINE_LB_ACME_DIRECTORY DOCKTRINE_PROBE_ROOTS; do
			value="$(container_env "$name")"
			[ -n "$value" ] || continue
			export "$name=$value"
			set -- -e "$name" "$@"
		done
		if [ -n "${MKEY:-}" ]; then
			export DOCKTRINE_MIGRATE_KEY="$MKEY" DOCKTRINE_MIGRATE_API
			DOCKTRINE_MIGRATE_API="$(mapi_base)"
			set -- -e DOCKTRINE_MIGRATE_KEY -e DOCKTRINE_MIGRATE_API "$@"
		fi
		exec docker run --rm -i --name "$HELPER_NAME" --network "$network" --security-opt label=disable \
			--cap-drop ALL --cap-add DAC_OVERRIDE --security-opt no-new-privileges \
			--entrypoint /app/docktrine-api -v "$MDIR:/state" -v "$INSTALL_DIR/data:/data:ro" "$@"
	)
}

mapi_base() {
	printf 'http://%s:3000/api' "$(docker inspect -f '{{range .NetworkSettings.Networks}}{{println .IPAddress}}{{end}}' docktrine | grep . | head -n 1)"
}

# mapi METHOD PATH BODY: asks Docktrine, with the key off the command line
mapi() {
	curl -fsS --max-time 30 -o /dev/null -X "$1" -H 'Content-Type: application/json' \
		-K <(printf 'header = "X-API-Key: %s"\n' "$MKEY") --data "$3" "$(mapi_base)$2" 2>>"$LOG_FILE"
}

# A temporary admin key, made in Docktrine's container and removed after
make_key() {
	MKEY="$(docker exec docktrine /app/docktrine-api migrate-npm key 2>>"$LOG_FILE" | tail -n 1)" && [ -n "$MKEY" ] ||
		die "Couldn't make a temporary API key in Docktrine." "Log: $LOG_FILE"
}

drop_key() {
	[ -n "${MKEY:-}" ] || return 0
	MKEY=""
	docker exec docktrine /app/docktrine-api migrate-npm drop-key >>"$LOG_FILE" 2>&1 ||
		warn "Couldn't remove the temporary API key \"install.sh migrate-npm (temporary)\": revoke it under Access, API keys."
}

# ---- NPM's container and compose file

# find_npm: sets NPM_CT, the running NPM that has ports 80 and 443, or the
# one this migration already works on
find_npm() {
	NPM_CT="$(mget npm_container)"
	if [ -n "$NPM_CT" ] && docker inspect "$NPM_CT" >/dev/null 2>&1; then
		return 0
	fi
	NPM_CT=""
	local name image
	while IFS=$'\t' read -r name image; do
		case "$image" in *nginx-proxy-manager*) ;; *) continue ;; esac
		NPM_CT="$name"
		docker port "$name" 80/tcp 2>/dev/null | grep -q ':80$' && return 0
	done < <(docker ps --format '{{.Names}}{{"\t"}}{{.Image}}' 2>/dev/null || true)
	[ -n "$NPM_CT" ]
}

npm_label() {
	docker inspect -f "{{ index .Config.Labels \"com.docker.compose.$1\" }}" "$NPM_CT" 2>/dev/null | sed 's/^<no value>$//'
}

# read_npm: how NPM runs. Sets NPM_FILE, NPM_DIR, NPM_PROJECT, NPM_SERVICE
# and NPM_ENV_FILE, from the state once the migration started.
read_npm() {
	NPM_FILE="$(mget npm_file)"
	if [ -n "$NPM_FILE" ]; then
		NPM_DIR="$(mget npm_dir)" NPM_PROJECT="$(mget npm_project)" NPM_SERVICE="$(mget npm_service)" NPM_ENV_FILE="$(mget npm_env_file)"
		return 0
	fi
	NPM_FILE="$(npm_label project.config_files)"
	NPM_DIR="$(npm_label project.working_dir)"
	NPM_PROJECT="$(npm_label project)"
	NPM_SERVICE="$(npm_label service)"
	NPM_ENV_FILE="$(npm_label project.environment_file)"
}

save_npm() {
	mset npm_container "$NPM_CT"
	mset npm_file "$NPM_FILE"
	mset npm_dir "$NPM_DIR"
	mset npm_project "$NPM_PROJECT"
	mset npm_service "$NPM_SERVICE"
	mset npm_env_file "$NPM_ENV_FILE"
}

# compose_npm FILE ARGS...: docker compose as NPM was started
compose_npm() {
	local file="$1"
	shift
	[ -z "$NPM_ENV_FILE" ] || set -- --env-file "$NPM_ENV_FILE" "$@"
	(cd "$NPM_DIR" && docker compose -p "$NPM_PROJECT" --project-directory "$NPM_DIR" -f "$file" "$@")
}

# npm_up: recreates NPM alone from its file: no pull, no build, nothing else
npm_up() {
	compose_npm "$NPM_FILE" up -d --no-deps --no-build --pull never "$NPM_SERVICE" >>"$LOG_FILE" 2>&1
}

# replace_file FILE: stdin becomes FILE at once, with its owner and mode;
# a link stays one
replace_file() {
	local file tmp
	file="$(readlink -f "$1")"
	tmp="$(mktemp "$file.XXXXXX")"
	cp -p "$file" "$tmp" && cat >"$tmp" && mv "$tmp" "$file"
}

# blocked WHAT [LINE...]: something that stops the switch-over
blocked() {
	MBLOCKED=1
	printf '\n%s✗%s %s\n' "$RED" "$RESET" "$1"
	shift
	local line
	for line in "$@"; do printf '    %s\n' "$line"; done
}

# npm_by_hand WHY: NPM runs in a way this can't change
npm_by_hand() {
	blocked "$1" \
		"This only changes NPM when one compose file on this machine describes it." \
		"NPM runs as container $NPM_CT, from $(docker inspect -f '{{.Config.Image}}' "$NPM_CT")." \
		"Its ports:" "$(docker port "$NPM_CT" | sed 's/^/  /;2,$s/^/    /')" \
		"Its volumes:" "$(docker inspect -f '{{range .Mounts}}{{if .Name}}{{.Name}}{{else}}{{.Source}}{{end}}:{{.Destination}}{{"\n"}}{{end}}' "$NPM_CT" | sed '/^$/d' | sed 's/^/  /;2,$s/^/    /')" \
		"Its networks:" "  $(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$NPM_CT")" \
		"Either write a docker-compose.yml with those (and its environment), start NPM from it" \
		"and run this again; or start it yourself with the same settings, except for" \
		"  -p 127.0.0.1:8080:80 -p 127.0.0.1:8443:443" \
		"and follow \"Put NPM behind the load balancer\" in $MIGRATE_DOCS"
}

# free_port FROM: the first free port from FROM
free_port() {
	local port="$1"
	while [ -n "$(port_holder "$port")" ]; do port=$((port + 1)); done
	printf '%s' "$port"
}

# check_npm_compose: whether NPM can be recreated with other ports and
# nothing else different. Leaves the edited file in $MDIR/npm-compose.new.
check_npm_compose() {
	if [ -z "$NPM_FILE" ] || [ -z "$NPM_SERVICE" ]; then
		npm_by_hand "NPM wasn't started by Docker Compose (docker run, or a tool)"
		return 0
	fi
	case "$NPM_FILE" in
	*,*) npm_by_hand "NPM is described by several compose files: $NPM_FILE"; return 0 ;;
	esac
	if [ ! -f "$NPM_FILE" ] || [ ! -d "$NPM_DIR" ]; then
		npm_by_hand "NPM's compose file, $NPM_FILE, isn't on this machine (Portainer keeps its own)"
		return 0
	fi
	local want image networks why
	if ! want="$(compose_npm "$NPM_FILE" config --hash "$NPM_SERVICE" 2>>"$LOG_FILE" | awk '{print $2}')" || [ -z "$want" ]; then
		blocked "docker compose can't read $NPM_FILE" "See $LOG_FILE"
		return 0
	fi
	if [ "$want" != "$(npm_label config-hash)" ]; then
		blocked "NPM isn't running as $NPM_FILE describes it" \
			"The file changed since, or an older Docker Compose started it. Recreate it at a quiet" \
			"moment (cd $NPM_DIR && docker compose up -d), check your sites, then run this again."
		return 0
	fi
	image="$(docker inspect -f '{{.Config.Image}}' "$NPM_CT")"
	if [ "$(docker image inspect -f '{{.Id}}' "$image" 2>/dev/null)" != "$(docker inspect -f '{{.Image}}' "$NPM_CT")" ]; then
		blocked "Recreating NPM would change its version: $image is another image now" \
			"Update NPM first (cd $NPM_DIR && docker compose up -d), check your sites, then run this again."
		return 0
	fi
	if ! docker port "$NPM_CT" 80/tcp 2>/dev/null | grep -q '^0\.0\.0\.0:80$' ||
		! docker port "$NPM_CT" 443/tcp 2>/dev/null | grep -q '^0\.0\.0\.0:443$'; then
		blocked "NPM doesn't have ports 80 and 443 on every address of this machine" \
			"$(docker port "$NPM_CT" | tr '\n' ';')" "Something in front of it may need to change too: follow $MIGRATE_DOCS by hand."
		return 0
	fi
	MHTTP="127.0.0.1:$(free_port 8080)"
	MHTTPS="127.0.0.1:$(free_port 8443)"
	networks="$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}},{{end}}' "$NPM_CT")"
	if ! why="$(helper none edit-npm --service "$NPM_SERVICE" --http "$MHTTP" --https "$MHTTPS" <"$NPM_FILE" 2>&1 >"$MDIR/npm-compose.new")"; then
		npm_by_hand "NPM's ports can't be changed in $NPM_FILE: $why"
		return 0
	fi
	# In its own directory, for relative paths
	if ! compose_npm "$NPM_FILE" config --format json >"$MDIR/config-before.json" 2>>"$LOG_FILE" ||
		! compose_npm "$MDIR/npm-compose.new" config --format json >"$MDIR/config-after.json" 2>>"$LOG_FILE"; then
		blocked "docker compose can't read $NPM_FILE" "See $LOG_FILE"
	elif ! why="$(helper none check-config --service "$NPM_SERVICE" --networks "$networks" 2>&1)"; then
		npm_by_hand "$why"
	else
		ok "NPM's ports can move to $MHTTP and $MHTTPS in $NPM_FILE"
	fi
	rm -f "$MDIR/config-before.json" "$MDIR/config-after.json"
}

# check_own_compose: the mounts Docktrine needs. Sets MSOCKET=1 when the
# Docker socket would be new, and leaves the edited file, when there's
# something to add, in $MDIR/docktrine-compose.new.
check_own_compose() {
	MSOCKET=0
	docker inspect -f '{{range .Mounts}}{{println .Destination}}{{end}}' docktrine | grep -qx '/var/run/docker.sock' || MSOCKET=1
	local why
	if ! why="$(helper none edit-docktrine <"$INSTALL_DIR/docker-compose.yml" 2>&1 >"$MDIR/docktrine-compose.new")"; then
		blocked "The load balancer's mounts can't be added to $INSTALL_DIR/docker-compose.yml: $why" \
			"Add them by hand as in step 2 of $MIGRATE_DOCS, then run this again."
		return 0
	fi
	if cmp -s "$MDIR/docktrine-compose.new" "$INSTALL_DIR/docker-compose.yml"; then
		rm -f "$MDIR/docktrine-compose.new"
		ok "Docktrine has the mounts the load balancer needs"
	elif [ "$MSOCKET" -eq 1 ]; then
		info "Docktrine's compose file gets the Docker socket and the load balancer's volume"
	else
		info "Docktrine's compose file gets the load balancer's volume"
	fi
}

# check_lb_image: whether the load balancer's image exists for this CPU
check_lb_image() {
	local arch manifest
	LB_IMAGE="$(helper none lb-image 2>>"$LOG_FILE")" || LB_IMAGE=""
	[ -n "$LB_IMAGE" ] || { blocked "Couldn't tell which load balancer image this release uses" "See $LOG_FILE"; return 0; }
	arch="$(docker version -f '{{.Server.Arch}}')"
	if [ "$(docker image inspect -f '{{.Architecture}}' "$LB_IMAGE" 2>/dev/null)" = "$arch" ]; then
		ok "The load balancer's image, $LB_IMAGE, is already here"
	elif ! manifest="$(docker manifest inspect "$LB_IMAGE" 2>>"$LOG_FILE")"; then
		blocked "The load balancer's image, $LB_IMAGE, can't be found" "See $LOG_FILE"
	elif grep -q '"architecture"' <<<"$manifest" && ! grep -q "\"architecture\": *\"$arch\"" <<<"$manifest"; then
		blocked "The load balancer's image, $LB_IMAGE, isn't built for this CPU ($arch)" \
			"arm64 images are built on request: see https://github.com/$GITHUB_REPO/issues"
	else
		ok "The load balancer's image exists for this CPU ($arch)"
	fi
}

# plan_hosts: reads NPM into plan.json and facts
plan_hosts() {
	local why
	docker rm -f "$HELPER_NAME" >/dev/null 2>&1 || true
	if ! why="$(helper container:docktrine plan --only "$MONLY" --skip "$MSKIP" 2>&1 >/dev/null)"; then
		MPLAN_ERROR="$why"
		return 1
	fi
	helper host reach 2>>"$LOG_FILE" && helper none facts >"$MDIR/facts" 2>>"$LOG_FILE" || { MPLAN_ERROR="See $LOG_FILE"; return 1; }
}

# ---- the check

# mtarget: which release to migrate on, and its image for the helper
mtarget() {
	detect_install
	[ "$INSTALLED" -eq 1 ] || die "There's no Docktrine install in $INSTALL_DIR." "Pass --dir if it's somewhere else."
	if [ -n "$(mget stage)" ] || { [ -z "$VERSION" ] && [ -n "$CURRENT_VERSION" ] && [ -n "$DOCKTRINE_VERSION" ] &&
		! version_lt "$CURRENT_VERSION" "$(normalize_version "$DOCKTRINE_VERSION")"; }; then
		ACTION=keep TARGET_IMAGE="$CURRENT_IMAGE" TARGET_VERSION="$CURRENT_VERSION"
	else
		VERSION="${VERSION:-$DOCKTRINE_VERSION}"
		UPGRADE=1
		decide
		[ "$ACTION" != downgrade ] || die "The migration doesn't go with a downgrade."
	fi
	HELPER_IMAGE="$TARGET_IMAGE"
	pull_image "$HELPER_IMAGE"
	docker run --rm --network none --cap-drop ALL --security-opt no-new-privileges --read-only --entrypoint grep "$HELPER_IMAGE" -q docktrine-migrate-npm-v1 /app/docktrine-api ||
		die "Docktrine $TARGET_VERSION doesn't have this migration." \
			"Use the installer of a release that has it, or pick one with --version."
}

# mcheck: everything that can be told without changing anything. Returns 1
# when the switch-over can't happen.
mcheck() {
	local now
	now="$(mget stage)"
	MBLOCKED=0
	[ "$(docker inspect -f '{{.State.Running}}' docktrine 2>/dev/null)" = true ] ||
		die "Docktrine isn't running." "Start it (cd $INSTALL_DIR && docker compose up -d), then run this again."
	find_npm || die "Nginx Proxy Manager isn't running on this machine." \
		"If another proxy has ports 80 and 443, follow $MIGRATE_DOCS."
	read_npm

	printf '\n%sChecking%s\n\n' "$BOLD" "$RESET"
	if [ "$ACTION" = upgrade ]; then
		info "Docktrine ${CURRENT_VERSION:-$CURRENT_IMAGE} will be upgraded to $TARGET_VERSION first"
	else
		ok "Docktrine ${TARGET_VERSION:-$TARGET_IMAGE} has the load balancer"
	fi
	if ! plan_hosts; then
		blocked "Couldn't read NPM's hosts" "$MPLAN_ERROR"
		[ "$now" = behind ] || check_npm_compose
		return 1
	fi
	if [ -z "$now" ] && [ -n "$(fact npm_https)" ]; then
		# Put behind the load balancer by hand: carry on from there
		now=behind
		[ "$MCHECK" -eq 1 ] || { save_npm; mset npm_http "$(fact npm_http)"; mset npm_https "$(fact npm_https)"; stage behind; }
	fi
	if [ -z "$now" ] && [ "$(fact router)" = lb ]; then
		die "Docktrine's load balancer already has ports 80 and 443, without NPM behind it." "There's nothing to migrate."
	fi
	[ -f "$MDIR/baseline.json" ] || run_logged "Looking at how every hostname answers now" helper host baseline ||
		die "Couldn't ask the hostnames how they answer." "Log: $LOG_FILE"

	printf '\n%sHostnames%s\n\n' "$BOLD" "$RESET"
	helper none report || die "Couldn't write the report."
	printf '\n%sThis machine%s\n\n' "$BOLD" "$RESET"
	if [ "$now" = behind ]; then
		ok "NPM is behind the load balancer, at $(fact npm_http) and $(fact npm_https)"
	else
		local port
		for port in 80 443; do info "Port $port is held by $(port_holder "$port")"; done
		check_npm_compose
		check_own_compose
		check_lb_image
		detect_firewall
		if [ -n "$FIREWALL" ]; then
			info "$FIREWALL is on: TCP 80 and 443 and UDP 443 get opened in it"
		elif [ "$NO_FIREWALL" -eq 1 ]; then
			warn "--no-firewall: make sure TCP 80 and 443 are open in this machine's firewall"
		else
			ok "No ufw or firewalld is on here"
		fi
		info "A firewall in front of this machine must let TCP 80 and 443 in, as it does for NPM"
		local line
		while IFS= read -r line; do
			[ -z "$line" ] || blocked "$line"
		done < <(fact blocker)
	fi
	[ "$MBLOCKED" -eq 0 ]
}

# ---- doing it

# mrun FUNCTION: runs it in the background, showing its output. A dropped
# SSH session doesn't stop it; Ctrl-C asks it to stop, and it then puts back
# what it was in the middle of. Sets MSTATUS instead of failing: in
# `mrun x || ...` bash would turn set -e off for the work itself.
mrun() {
	local log="$MDIR/run.log" pid shown=0 size
	MSTATUS=0
	: >"$log"
	set -m
	(
		exec 3>&1
		trap '' HUP INT
		trap 'exit 130' TERM
		trap 'mcleanup $?' EXIT
		"$1"
	) >"$log" 2>&1 </dev/null &
	pid=$!
	set +m
	trap 'printf "\n"; warn "Stopping, once the step under way is done..."; kill -TERM "$pid" 2>/dev/null || true' INT TERM
	while :; do
		local alive=1
		kill -0 "$pid" 2>/dev/null || alive=0
		size="$(wc -c <"$log")"
		if [ "$size" -gt "$shown" ]; then
			tail -c "+$((shown + 1))" "$log" | head -c "$((size - shown))"
			shown="$size"
		fi
		[ "$alive" -eq 1 ] || break
		sleep 0.3 || true
	done
	trap - INT TERM
	wait "$pid" || MSTATUS=$?
}

# mcleanup STATUS: however the work ended, leave sites answering
mcleanup() {
	# Stopped in the middle of a command whose output goes to the log, this
	# would too
	exec >&3 2>&3
	trap - EXIT
	trap '' TERM
	set +e
	case "$(mget stage)" in
	upgrading | mounts | switching) [ "$1" -eq 0 ] || mrepair ;;
	esac
	drop_key
	exit "$1"
}

# mrepair: puts back what a killed run was in the middle of
mrepair() {
	local now
	now="$(mget stage)"
	docker rm -f "$HELPER_NAME" >/dev/null 2>&1 || true
	case "$now" in
	upgrading)
		warn "The upgrade was interrupted: starting Docktrine"
		BACKUP="$(mget backup)"
		if start; then
			stage ""
		elif [ -n "$BACKUP" ] && [ "$(env_value DOCKTRINE_IMAGE)" != "$(mget old_image)" ]; then
			put_back_docktrine
		else
			show_logs
			warn "Docktrine doesn't start. Your sites are still on NPM."
			return 1
		fi
		;;
	restoring)
		BACKUP="$(mget backup)"
		put_back_docktrine
		;;
	mounts)
		warn "Putting Docktrine's compose file back"
		put_back_mounts && stage ""
		;;
	switching)
		put_back_npm && stage ""
		;;
	esac
}

# put_back_docktrine: data/ and .env from before the upgrade
put_back_docktrine() {
	warn "Going back to $(mget old_image)"
	stage restoring
	compose down >>"$LOG_FILE" 2>&1 || true
	if [ -d "$INSTALL_DIR/data" ]; then
		mv "$INSTALL_DIR/data" "$INSTALL_DIR/data.failed-$(date +%Y%m%d-%H%M%S)"
	fi
	tar -C "$INSTALL_DIR" -xzf "$BACKUP" data .env && start && stage "" && ok "Docktrine is back on $(mget old_image), with its data from before"
}

put_back_mounts() {
	[ -f "$MDIR/docktrine-compose.before" ] || return 0
	replace_file "$INSTALL_DIR/docker-compose.yml" <"$MDIR/docktrine-compose.before" &&
		{ [ ! -f "$MDIR/env.before" ] || replace_file "$INSTALL_DIR/.env" <"$MDIR/env.before"; } && start
}

# put_back_npm: NPM on ports 80 and 443 again, the load balancer off. What
# changed in NPM's file since (by someone else) stays.
put_back_npm() {
	local i failed=0
	read_npm
	warn "Putting NPM back on ports 80 and 443"
	[ -n "${MKEY:-}" ] || MKEY="$(docker exec docktrine /app/docktrine-api migrate-npm key 2>>"$LOG_FILE" | tail -n 1)" || true
	mapi PATCH /lb/settings '{"router":"npm","npm_http":"","npm_https":""}' || failed=1
	docker stop docktrine-lb >>"$LOG_FILE" 2>&1 || true
	if [ -f "$MDIR/npm-compose.before" ] && { [ "$(sha "$NPM_FILE")" = "$(mget npm_sha)" ] || cmp -s "$NPM_FILE" "$MDIR/npm-compose.before"; }; then
		replace_file "$NPM_FILE" <"$MDIR/npm-compose.before"
	else
		helper none edit-npm --service "$NPM_SERVICE" --http 80 --https 443 <"$NPM_FILE" >"$MDIR/npm-compose.new" 2>>"$LOG_FILE" &&
			[ -s "$MDIR/npm-compose.new" ] && replace_file "$NPM_FILE" <"$MDIR/npm-compose.new"
	fi || { warn "Couldn't change $NPM_FILE: publish ports 80 and 443 in it yourself, and run docker compose up -d there"; return 1; }
	for i in 1 2 3 4 5; do
		if npm_up; then
			ok "NPM has ports 80 and 443 again"
			if [ "$failed" -eq 1 ]; then
				# Docktrine would start the load balancer again within a minute
				mapi PATCH /lb/settings '{"router":"npm","npm_http":"","npm_https":""}' || {
					warn "Docktrine didn't take the change that turns its load balancer off. Once it answers, run this again."
					return 1
				}
			fi
			return 0
		fi
		sleep 2
	done
	warn "NPM didn't start: see $LOG_FILE, and run docker compose up -d in $NPM_DIR"
	return 1
}

# lb_answers: the load balancer runs and listens on both ports
lb_answers() {
	[ "$(docker inspect -f '{{.State.Running}}' docktrine-lb 2>/dev/null)" = true ] &&
		(: </dev/tcp/127.0.0.1/443) 2>/dev/null && (: </dev/tcp/127.0.0.1/80) 2>/dev/null
}

# do_migrate: the switch-over, unless it's done, then the hostnames
do_migrate() {
	if [ "$(mget stage)" != behind ]; then
		if [ "$ACTION" = upgrade ]; then
			local was
			was="$(busy)"
			[ -z "$was" ] || die "Docktrine is busy: $was" "Run this again when it's done. Nothing was changed."
			mset old_image "$CURRENT_IMAGE"
			mset backup ""
			stage upgrading
			# As the nightly updates do: goes back by itself when it fails
			UNATTENDED=1 UPDATE_BY="install.sh --migrate-npm"
			upgrade
			UNATTENDED=0
			stage ""
			AUTO_UPDATE="$(env_value DOCKTRINE_AUTO_UPDATE)"
			[ -z "$AUTO_UPDATE" ] || install_updater
		fi
		do_mounts
		do_switch
	fi
	do_moves
}

do_mounts() {
	if [ -f "$MDIR/docktrine-compose.new" ]; then
		cp -p "$INSTALL_DIR/docker-compose.yml" "$MDIR/docktrine-compose.before"
		cp -p "$INSTALL_DIR/.env" "$MDIR/env.before"
		stage mounts
		replace_file "$INSTALL_DIR/docker-compose.yml" <"$MDIR/docktrine-compose.new"
		mset docktrine_sha "$(sha "$INSTALL_DIR/docker-compose.yml")"
		# The socket is for the load balancer: the gateway doesn't become a
		# node, unless someone chose that already
		if [ "$MSOCKET" -eq 1 ] && [ -z "$(env_value DOCKTRINE_LOCAL_NODE)" ]; then
			set_env DOCKTRINE_LOCAL_NODE false
		fi
		if ! start; then
			show_logs
			die "Docktrine didn't start with the new mounts. Your sites are still on NPM."
		fi
		rm -f "$MDIR/docktrine-compose.new"
		stage ""
		ok "Added the load balancer's mounts to $INSTALL_DIR/docker-compose.yml"
	fi
}

do_switch() {
	setup_firewall
	[ "${FIREWALL_FAILED:-0}" -eq 0 ] || die "Ports 80 and 443 couldn't be opened in $FIREWALL, so nothing was switched over." \
		"The load balancer, unlike NPM, needs them open there. See $LOG_FILE"
	if ! docker image inspect "$LB_IMAGE" >/dev/null 2>&1; then
		run_logged "Pulling $LB_IMAGE" docker pull "$LB_IMAGE" ||
			die "Couldn't pull $LB_IMAGE. Your sites are still on NPM." "Log: $LOG_FILE"
	fi
	make_key
	local email
	email="${LE_EMAIL:-$(fact email)}"
	if [ -n "$email" ]; then
		mapi PATCH /lb/settings "{\"acme_email\":\"$(json_escape "$email")\"}" || die "Docktrine refused $email as the email for certificates." "Log: $LOG_FILE"
	fi

	# Asked for again: an upgrade may have taken a while
	check_npm_compose
	[ "$MBLOCKED" -eq 0 ] || die "NPM changed since the check. Your sites are still on it; run this again."
	save_npm
	cp -p "$NPM_FILE" "$MDIR/npm-compose.before"
	mset npm_http "$MHTTP"
	mset npm_https "$MHTTPS"
	step "Switching over: every hostname is down for a few seconds"
	stage switching
	replace_file "$NPM_FILE" <"$MDIR/npm-compose.new"
	mset npm_sha "$(sha "$NPM_FILE")"
	npm_up || die "NPM didn't start on its new ports." "Log: $LOG_FILE"
	mapi PATCH /lb/settings "{\"npm_http\":\"$MHTTP\",\"npm_https\":\"$MHTTPS\"}" ||
		die "Docktrine didn't turn the load balancer on." "Log: $LOG_FILE"
	local start=$SECONDS
	until lb_answers; do
		# Crashing at every start: waiting longer only makes the outage longer
		[ $((SECONDS - start)) -lt 30 ] && [ "$(docker inspect -f '{{.RestartCount}}' docktrine-lb 2>/dev/null || echo 0)" -lt 5 ] || {
			docker logs --tail 20 docktrine-lb 2>&1 | sed 's/^/    /' || true
			compose logs --tail 20 --no-color docktrine 2>&1 | grep -i 'load balancer' | tail -n 3 | sed 's/^/    /' || true
			die "The load balancer didn't start."
		}
		sleep 0.5
	done
	step "Comparing every hostname with how it answered before"
	local bad
	if ! bad="$(helper host compare 2>&1)"; then
		printf '%s\n' "$bad" | sed 's/^/    /'
		die "Some hostnames answer worse behind the load balancer."
	fi
	if [ "$NO_FIREWALL" -eq 0 ] && ! bad="$(helper container:docktrine firewall 2>&1)"; then
		printf '%s\n' "$bad" | sed 's/^/    /'
		die "This machine's firewall seems to stop visitors from reaching the load balancer." \
			"Open TCP 80 and 443 in it and run this again, or add --no-firewall to skip this check."
	fi
	stage behind
	rm -f "$MDIR/npm-compose.new"
	ok "NPM is behind the load balancer, and every hostname answers as before"
}

do_moves() {
	local id names status why failed=0 row=0 moved=0 list
	[ -n "${MKEY:-}" ] || make_key
	helper host import 2>>"$LOG_FILE" || die "Couldn't import NPM's hosts. They're all still on NPM, behind the load balancer." "Log: $LOG_FILE"
	list="$(helper none moves)" || die "Couldn't list what's left to move."
	while read -r id names; do
		[ -n "$id" ] || continue
		step "Moving $names"
		status=0
		why="$(helper host move --unit "$id" </dev/null 2>&1)" || status=$?
		case "$status" in
		0) ok "$names is on the load balancer"; row=0 moved=$((moved + 1)) ;;
		10)
			warn "$names stays on NPM: it answered worse"
			printf '%s\n' "$why" | sed 's/^/    /'
			failed=$((failed + 1)) row=$((row + 1))
			;;
		*)
			printf '%s\n' "$why" | sed 's/^/    /'
			die "Stopped at $names, which may not answer as it should." \
				"See docktrine lb status. To put everything back on NPM: install.sh --migrate-npm-undo"
			;;
		esac
		if [ "$row" -ge 2 ]; then
			die "Two in a row didn't work, so this stopped: more could use up Let's Encrypt's limits." \
				"Every hostname answers. Fix the cause and run this again: it carries on from here."
		fi
	done <<<"$list"
	[ "$moved" -eq 0 ] || ok "Moved $moved"
	[ "$failed" -eq 0 ] || warn "$failed stayed on NPM; run this again to try them again"
}

# ---- the way back, and retiring NPM

do_undo() {
	local was why
	was="$(mget stage)"
	make_key
	case "$was" in
	retiring | retired) restart_npm ;;
	esac
	stage undoing
	mapi PATCH /lb/settings '{"router":"npm"}' || warn "Docktrine doesn't answer: going on without it"
	# One by one while NPM is behind it, which nobody notices; what can't
	# go this way goes with the ports below
	if plan_hosts; then
		helper host unmove 2>>"$LOG_FILE" || warn "Some hostnames go back with the ports instead: see $LOG_FILE"
	fi
	put_back_npm || die "The way back isn't finished: run this again."
	if [ -f "$MDIR/baseline.json" ] && ! why="$(helper host compare --cert-wait 45s 2>&1)"; then
		warn "These answer differently than before the migration:"
		printf '%s\n' "$why" | sed 's/^/    /'
	else
		ok "Every hostname NPM has answers as before the migration"
	fi
	rm -f "$MDIR/baseline.json" "$MDIR/moves.json" "$MDIR/plan.json" "$MDIR/facts" "$MDIR/env.npm"
	local key
	for key in npm_container npm_file npm_dir npm_project npm_service npm_env_file npm_http npm_https npm_sha; do mset "$key" ""; done
	stage ""
}

# restart_npm: NPM again, behind the load balancer, after it was retired
restart_npm() {
	read_npm
	npm_up || die "NPM didn't start again." "Log: $LOG_FILE"
	if [ -f "$MDIR/env.npm" ]; then
		{
			grep -v '^[[:space:]]*DOCKTRINE_NPM_\(URL\|EMAIL\|PASSWORD\)=' "$INSTALL_DIR/.env" || true
			cat "$MDIR/env.npm"
		} >"$MDIR/.env.new"
		replace_file "$INSTALL_DIR/.env" <"$MDIR/.env.new"
		rm -f "$MDIR/.env.new"
		start || die "Docktrine didn't start again." "Log: $LOG_FILE"
	fi
	mapi PATCH /lb/settings "{\"npm_http\":\"$(mget npm_http)\",\"npm_https\":\"$(mget npm_https)\"}" ||
		die "Docktrine didn't put NPM behind the load balancer again." "Log: $LOG_FILE"
	sleep 3
}

do_retire() {
	make_key
	stage retiring
	mapi PATCH /lb/settings '{"npm_http":"","npm_https":""}' || die "Docktrine didn't take the change. Nothing else was changed; run this again."
	sleep 3
	local bad
	if [ -f "$MDIR/baseline.json" ] && ! bad="$(helper host compare 2>&1)"; then
		printf '%s\n' "$bad" | sed 's/^/    /'
		mapi PATCH /lb/settings "{\"npm_http\":\"$(mget npm_http)\",\"npm_https\":\"$(mget npm_https)\"}" && stage behind
		die "Some hostnames answer worse without NPM, so it stays."
	fi
	if [ ! -f "$MDIR/env.npm" ]; then
		grep '^[[:space:]]*DOCKTRINE_NPM_\(URL\|EMAIL\|PASSWORD\)=' "$INSTALL_DIR/.env" >"$MDIR/.env.npm.tmp" || true
		mv "$MDIR/.env.npm.tmp" "$MDIR/env.npm"
	fi
	set_env DOCKTRINE_NPM_URL ""
	set_env DOCKTRINE_NPM_EMAIL ""
	set_env DOCKTRINE_NPM_PASSWORD ""
	start || die "Docktrine didn't start without NPM's settings." "Log: $LOG_FILE"
	compose_npm "$NPM_FILE" stop "$NPM_SERVICE" >>"$LOG_FILE" 2>&1 || die "Couldn't stop NPM." "Log: $LOG_FILE"
	stage retired
	ok "NPM is stopped. Its container and volumes are still here"
}

# ---- the commands

# mstart: what all of them need first
mstart() {
	docker_ready || die "Docker isn't running."
	docker compose version >/dev/null 2>&1 || die "Docker Compose isn't available."
	umask 077
	if [ "$MCHECK" -eq 1 ]; then
		local real="$INSTALL_DIR/migrate-npm"
		MDIR="$(mktemp -d)"
		# shellcheck disable=SC2064
		trap "rm -rf '$MDIR'" EXIT
		[ ! -f "$real/state" ] || cp "$real/state" "$MDIR/state"
		[ ! -f "$real/moves.json" ] || cp "$real/moves.json" "$MDIR/moves.json"
		return 0
	fi
	[ -f "$INSTALL_DIR/.env" ] || die "There's no Docktrine install in $INSTALL_DIR." "Pass --dir if it's somewhere else."
	MDIR="$INSTALL_DIR/migrate-npm"
	mkdir -p "$MDIR"
	# The nightly update takes the same lock
	local lock=/run/docktrine-update.lock
	[ -w /run ] || lock=/tmp/docktrine-update.lock
	exec 9>"$lock"
	if command -v flock >/dev/null 2>&1 && ! flock -n 9; then
		# After a run was killed, a command it started may still be finishing
		step "Waiting for another run to finish"
		flock -w 60 9 || die "Another migration or update of Docktrine is running." \
			"A migration goes on when its terminal closes: follow it with tail -f $MDIR/run.log"
	fi
}

migrate_npm() {
	MKEY="" MSOCKET=0 LB_IMAGE=""
	mstart
	local now
	now="$(mget stage)"
	case "$now" in
	"" | behind) ;;
	retired) die "NPM is retired: there's nothing left to migrate." "To go back to it: install.sh --migrate-npm-undo" ;;
	*)
		[ "$MCHECK" -eq 0 ] || die "An earlier run stopped half way ($now)." "Run this without --check to repair it."
		case "$now" in
		retiring) die "Retiring NPM was interrupted." "Finish it with --retire-npm, or go back with --migrate-npm-undo." ;;
		undoing) die "Going back to NPM was interrupted." "Finish it with --migrate-npm-undo." ;;
		esac
		detect_install
		HELPER_IMAGE="$CURRENT_IMAGE"
		mrun mrepair_run
		[ "$MSTATUS" -eq 0 ] || die "Couldn't repair what the last run left half done." "See $MDIR/run.log and $LOG_FILE"
		# Anything could have changed since
		rm -f "$MDIR/baseline.json"
		;;
	esac
	if [ -z "$(mget stage)" ] && [ "$MCHECK" -eq 0 ]; then
		# Nothing switched over yet, so look again
		rm -f "$MDIR/baseline.json" "$MDIR/moves.json" "$MDIR/docktrine-compose.new"
	fi
	mtarget
	if ! mcheck; then
		die "The migration can't start until that's fixed. Nothing was changed."
	fi
	if [ "$MCHECK" -eq 1 ]; then
		printf '\n'
		ok "Ready. Nothing was changed; run this without --check to start"
		return 0
	fi

	now="$(mget stage)"
	local todo
	todo="$(fact move)"
	if [ "$now" != behind ]; then
		if [ "$MSOCKET" -eq 1 ] && [ "$ALLOW_SOCKET" -eq 0 ]; then
			printf '\n'
			warn "The load balancer needs this machine's Docker socket mounted in Docktrine."
			info "That amounts to root on this gateway for whoever controls Docktrine, an admin's"
			info "API key included, not only on the nodes."
			if [ "$ASSUME_YES" -eq 1 ] || ! have_tty; then
				die "Mounting the Docker socket needs a yes of its own: add --allow-docker-socket." "Nothing was changed."
			fi
			local answer
			printf 'Mount the Docker socket in Docktrine? [y/N] '
			read -r answer </dev/tty || answer=""
			case "$answer" in
			[Yy] | [Yy][Ee][Ss]) ;;
			*) die "Nothing was changed." ;;
			esac
		fi
		if [ -z "$LE_EMAIL" ] && [ -z "$(fact email)" ]; then
			LE_EMAIL="$(ask "Email for Let's Encrypt, about certificates (optional)")"
		fi
		printf '\nThis puts NPM behind the load balancer, with every hostname down for a few\n'
		printf 'seconds, then moves %s of its hosts one at a time. New connections to each can\n' "$todo"
		printf 'fail for about 5 seconds while its certificate arrives. If a hostname answers\n'
		printf 'worse, it goes back to NPM.\n'
	elif [ "$todo" -gt 0 ]; then
		printf '\nThis moves %s more of NPM'"'"'s hosts, one at a time. New connections to each can fail\n' "$todo"
		printf 'for about 5 seconds while its certificate arrives.\n'
	fi
	if [ "$now" != behind ] || [ "$todo" -gt 0 ]; then
		[ "$ASSUME_YES" -eq 1 ] || have_tty || die "There's no terminal to ask on: add -y to go ahead." "Nothing was changed."
		confirm "Go ahead?" || die "Nothing was changed."
	fi
	printf '\n'
	mrun do_migrate
	[ "$MSTATUS" -eq 0 ] || die "The migration stopped." "Sites answer through NPM or the load balancer, as said above. Run this again to carry on." \
		"What it did: $MDIR/run.log"
	HELPER_IMAGE="$TARGET_IMAGE"
	plan_hosts || die "Couldn't read NPM's hosts again." "$MPLAN_ERROR"
	offer_router
	migrate_summary
}

mrepair_run() { mrepair; }

# offer_router: new deploys to the load balancer, once every app is on it
offer_router() {
	[ "$(fact router)" != lb ] || return 0
	printf '\n'
	if [ "$(fact apps_left)" -ne 0 ]; then
		info "New deploys still put hostnames on NPM: that changes once every app has moved."
		return 0
	fi
	info "Every app's hostname is on the load balancer. New deploys still go to NPM."
	if mconfirm "Send new deploys to the load balancer?"; then
		mrun do_router
		[ "$MSTATUS" -eq 0 ] || die "Couldn't change where deploys go."
	else
		info "Run this again when you want to."
	fi
}

do_router() {
	make_key
	mapi PATCH /lb/settings '{"router":"lb"}' || die "Docktrine didn't take the change." "Log: $LOG_FILE"
	ok "New deploys go to the load balancer"
}

migrate_summary() {
	printf '\n%sWhere things are%s\n\n' "$BOLD" "$RESET"
	helper none report || true
	local left dir_arg=""
	[ "$INSTALL_DIR" = "$DEFAULT_DIR" ] || dir_arg=" --dir $INSTALL_DIR"
	left="$(fact left)"
	printf '\n'
	if [ -n "$left" ]; then
		info "Still on NPM, which keeps serving them: $left"
		info "Run this again after fixing what they need."
	else
		info "Nothing is left on NPM. After a few quiet days, stop it with: install.sh --retire-npm$dir_arg"
	fi
	info "To go back to NPM: install.sh --migrate-npm-undo$dir_arg"
	printf '\n'
}

migrate_undo() {
	MKEY=""
	mstart
	case "$(mget stage)" in
	behind | undoing | retiring | retired) ;;
	switching) ;;
	*) die "NPM isn't behind the load balancer because of this installer, so there's nothing to undo." \
		"If you did it by hand: $MIGRATE_DOCS" ;;
	esac
	detect_install
	HELPER_IMAGE="$CURRENT_IMAGE"
	find_npm || die "NPM's container is gone, so this can't go back to it."
	read_npm
	[ -f "$NPM_FILE" ] || die "NPM's compose file, $NPM_FILE, is gone." "The one from before the migration is $MDIR/npm-compose.before"
	printf '\nThis puts NPM back on ports 80 and 443, with every hostname down for a few seconds,\n'
	printf 'and turns the load balancer off. Docktrine stays on %s: going back to the\n' "${CURRENT_VERSION:-this release}"
	printf 'database from before would lose what was deployed since.\n'
	if plan_hosts; then
		if [ -n "$(fact not_in_npm)" ]; then
			printf '\n'
			warn "NPM has never had these, so they stop working: $(fact not_in_npm)"
			info "Deploy the apps among them again afterwards (with one replica), or add them in NPM."
		fi
	elif [ "$(mget stage)" != retired ]; then
		warn "Couldn't read NPM's hosts, so this can't tell whether some have no host there."
	else
		warn "Hostnames that were only ever on the load balancer stop working: NPM doesn't have them."
	fi
	[ "$ASSUME_YES" -eq 1 ] || have_tty || die "There's no terminal to ask on: add -y to go ahead." "Nothing was changed."
	confirm "Go back to NPM?" || die "Nothing was changed."
	printf '\n'
	mrun do_undo
	[ "$MSTATUS" -eq 0 ] || die "The way back stopped." "Run this again to carry on." "What it did: $MDIR/run.log"
	offer_socket
	printf '\n'
	ok "NPM has ports 80 and 443 again"
	info "Rules added to the firewall for the load balancer are still there."
	printf '\n'
}

# offer_socket: after going back, Docktrine no longer needs Docker's socket,
# if this migration added it and nothing else uses it
offer_socket() {
	[ -f "$MDIR/docktrine-compose.before" ] && [ "$(sha "$INSTALL_DIR/docker-compose.yml")" = "$(mget docktrine_sha)" ] || return 0
	! docker inspect docktrine-wg >/dev/null 2>&1 || return 0
	printf '\n'
	info "Docktrine still has this machine's Docker socket, which only the load balancer needed."
	if mconfirm "Take it out again?"; then
		docker rm -fv docktrine-lb >>"$LOG_FILE" 2>&1 || true
		replace_file "$INSTALL_DIR/docker-compose.yml" <"$MDIR/docktrine-compose.before"
		if ! start; then
			show_logs
			die "Docktrine didn't start again. NPM serves your sites."
		fi
		rm -f "$MDIR/docktrine-compose.before"
		ok "Docktrine no longer has the Docker socket"
	fi
}

retire_npm() {
	MKEY=""
	mstart
	case "$(mget stage)" in
	retired) ok "NPM is retired already"; return 0 ;;
	behind | retiring) ;;
	*) die "NPM isn't behind the load balancer, so it can't be retired." "Start with --migrate-npm." ;;
	esac
	detect_install
	HELPER_IMAGE="$CURRENT_IMAGE"
	find_npm || die "NPM's container is gone."
	read_npm
	if plan_hosts; then
		[ -z "$(fact left)" ] || die "NPM still serves: $(fact left)" \
			"Run --migrate-npm to see what each needs. Delete or disable in NPM the ones you don't want any more."
		[ -z "$(fact streams)" ] || die "NPM still forwards ports: $(fact streams) (streams)" \
			"Make them tcp or udp routes (docktrine routes add), then delete or disable them in NPM."
		[ "$(fact router)" = lb ] || die "New deploys still go to NPM." "Run --migrate-npm again to send them to the load balancer."
	elif [ "$(mget stage)" != retiring ]; then
		die "Couldn't read NPM's hosts, so this can't tell whether any is still on it." "$MPLAN_ERROR"
	fi
	printf '\nThis stops NPM and takes its settings out of %s/.env. Its container and\n' "$INSTALL_DIR"
	printf 'volumes stay, so --migrate-npm-undo can still go back to it.\n'
	[ "$ASSUME_YES" -eq 1 ] || have_tty || die "There's no terminal to ask on: add -y to go ahead." "Nothing was changed."
	confirm "Retire NPM?" || die "Nothing was changed."
	printf '\n'
	mrun do_retire
	[ "$MSTATUS" -eq 0 ] || die "Retiring NPM stopped." "Run this again to carry on." "What it did: $MDIR/run.log"
	printf '\n'
	info "Once you're sure, delete it: cd $NPM_DIR && docker compose down (add -v for its volumes)."
	printf '\n'
}

main() {
	set -euo pipefail
	KEEP_NOTE=""
	BACKUP=""
	setup_colors
	parse_args "$@"
	check_system
	if [ "$AUTO" -eq 1 ]; then
		auto_update
		return
	fi
	case "$MIGRATE" in
	migrate) migrate_npm; return ;;
	undo) migrate_undo; return ;;
	retire) retire_npm; return ;;
	esac
	decide
	ask_settings
	show_plan
	install_docker
	case "$ACTION" in
	install) install ;;
	keep) keep ;;
	upgrade | downgrade) upgrade ;;
	esac
	install_updater
	check_npm
	if [ "$UNATTENDED" -eq 0 ]; then
		finish
	fi
}

main "$@"
