#!/usr/bin/env bash
#
# Docktrine node installer
#
# Turns this machine into a Docktrine node: installs Docker if needed,
# creates the user Docktrine signs in as, then connects the node to your
# Docktrine server, which records it and starts its ingress.
#
# When Docktrine's WireGuard network is on, the node joins over it: it runs
# docktrine-wg, which dials out to the gateway, so it opens no port and
# Docktrine reaches its SSH over the tunnel.
#
# Get the command for a new node from Docktrine (Nodes > Add node, or
# `docktrine nodes join`). It looks like:
#
#   curl -fsSL https://docktrine.example.com/join/dkj_... | sudo bash
#
# Or run this file yourself:
#
#   sudo bash install-node.sh --url https://docktrine.example.com --token dkj_...
#
# On a machine that's a node already, this only installs gVisor, for apps
# with sandbox: gvisor:
#
#   sudo bash install-node.sh --with-gvisor
#
# Run it again any time: every step is skipped when it's already done.
#
# On NixOS, the module in nix/node.nix sets up Docker, SSH, the user and
# gVisor, and this only joins the machine:
# https://github.com/Zeptile/docktrine/blob/main/deploy/README.md#nixos

# Filled in when Docktrine serves this script for a join
DOCKTRINE_URL=""
JOIN_TOKEN=""

SSH_USER="docktrine"
LOG_FILE="/var/log/docktrine-node-install.log"

# gVisor's release and the SHA-512 of its gvisor.tar.zstd, by uname -m, from
# https://storage.googleapis.com/gvisor/releases/release/<version>/<arch>/
GVISOR_VERSION="20261221.0"
GVISOR_SHA512_x86_64="d0c91b4fc45192c864f18097fbe455f475c7841c361fa1509686769693525e5eb4f3d30e1ddebc2fa3bd49aca3b9ef954c2459c108c12a290df95ba237db116f"
GVISOR_SHA512_aarch64="1712f1847819f1d8c921110570d8b444f6e1e87f50637d16156eb925220f31929b14e5fd7664878c493e9a8d351e65b7d3708052d343d14ab1c05f5c5d987fea"
GVISOR_DIR="/usr/local/lib/gvisor"

# What the NixOS module set up (nix/node.nix), as key=value lines
NIXOS_NODE="/etc/docktrine/nixos-node"

usage() {
	cat <<'EOF'
Usage: sudo bash install-node.sh --url <docktrine url> --token <join token> [options]
       sudo bash install-node.sh --with-gvisor

Turns this machine into a Docktrine node. The second form is for one that is
a node already: it installs gVisor and nothing else.

Options:
  --url URL         Your Docktrine server, e.g. https://docktrine.example.com
  --token TOKEN     The join token (dkj_...) from Nodes > Add node
  --address ADDR    Address Docktrine should reach this node at, if it can't
                    work it out (e.g. a private IP or a DNS name)
  --firewall-from ADDR
                    Where Docktrine's connections come from, for the firewall
                    rules: IPs or CIDRs, comma-separated (default: the
                    address of --url).
                    Use "any" to allow everyone
  --no-firewall     Leave ufw and firewalld alone
  --with-gvisor     Install gVisor too, for apps with sandbox: gvisor
  -y, --yes         Don't ask for confirmation
  -h, --help        Show this help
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

confirm() {
	[ "$ASSUME_YES" = 1 ] && return 0
	# Piped into bash, stdin is the script itself: ask on the terminal. With
	# no terminal (automation), go ahead.
	if ! (: </dev/tty) 2>/dev/null; then
		return 0
	fi
	local answer
	printf '%s [Y/n] ' "$1"
	read -r answer </dev/tty || answer=""
	case "$answer" in
	"" | [Yy] | [Yy][Ee][Ss]) return 0 ;;
	*) return 1 ;;
	esac
}

# ---------------------------------------------------------------- checks

parse_args() {
	ASSUME_YES=0
	ADDRESS=""
	FIREWALL_FROM=""
	NO_FIREWALL=0
	WITH_GVISOR=0
	ONLY_GVISOR=0
	while [ $# -gt 0 ]; do
		case "$1" in
		--url) DOCKTRINE_URL="${2:-}"; shift 2 ;;
		--url=*) DOCKTRINE_URL="${1#*=}"; shift ;;
		--token) JOIN_TOKEN="${2:-}"; shift 2 ;;
		--token=*) JOIN_TOKEN="${1#*=}"; shift ;;
		--address) ADDRESS="${2:-}"; shift 2 ;;
		--address=*) ADDRESS="${1#*=}"; shift ;;
		--firewall-from) FIREWALL_FROM="${2:-}"; shift 2 ;;
		--firewall-from=*) FIREWALL_FROM="${1#*=}"; shift ;;
		--no-firewall) NO_FIREWALL=1; shift ;;
		--with-gvisor) WITH_GVISOR=1; shift ;;
		-y | --yes) ASSUME_YES=1; shift ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "Unknown option: $1" ;;
		esac
	done
	DOCKTRINE_URL="${DOCKTRINE_URL%/}"
	if [ "$WITH_GVISOR" = 1 ] && [ -z "$JOIN_TOKEN" ]; then
		ONLY_GVISOR=1
		return
	fi
	if [ -z "$DOCKTRINE_URL" ] || [ -z "$JOIN_TOKEN" ]; then
		usage >&2
		die "Missing --url or --token." \
			"Copy the full command from Docktrine: Nodes > Add node."
	fi
}

check_system() {
	if [ "$(id -u)" -ne 0 ]; then
		die "This installer needs root." \
			"Run it with sudo: curl -fsSL <url> | sudo bash"
	fi
	if [ "$(uname -s)" != "Linux" ]; then
		die "Docktrine nodes run Linux; this is $(uname -s)."
	fi
	command -v curl >/dev/null 2>&1 || die "curl is missing." "Install it with your package manager, then run this again."

	OS_NAME="Linux"
	if [ -r /etc/os-release ]; then
		# shellcheck disable=SC1091
		OS_NAME="$(. /etc/os-release && echo "${PRETTY_NAME:-${NAME:-Linux}}")"
	fi
	HOSTNAME_FQDN="$(hostname -f 2>/dev/null || hostname 2>/dev/null || cat /etc/hostname 2>/dev/null || echo node)"

	: >>"$LOG_FILE" 2>/dev/null || LOG_FILE="$(mktemp)"
	chmod 600 "$LOG_FILE" 2>/dev/null || true
}

# fetch_join_info: GET the join; sets JOIN_INFO (key=value lines) and
# HTTP_STATUS
fetch_join_info() {
	local out
	out="$(curl -sS -w '\n%{http_code}' -A "docktrine-node-installer" \
		--connect-timeout 15 --max-time 60 "$DOCKTRINE_URL/api/join/$JOIN_TOKEN" 2>&1)" || {
		die "Couldn't reach Docktrine at $DOCKTRINE_URL." \
			"${out##*$'\n'}" \
			"Check that this machine can open that address (try: curl -I $DOCKTRINE_URL)."
	}
	HTTP_STATUS="${out##*$'\n'}"
	JOIN_INFO="${out%$'\n'*}"
}

# field NAME: a value from the key=value lines in $JOIN_INFO
field() {
	printf '%s\n' "$JOIN_INFO" | sed -n "s/^$1=//p" | head -n 1
}

fetch_join() {
	fetch_join_info
	if [ "$HTTP_STATUS" != 200 ]; then
		local message joined
		message="$(field error)"
		joined="$(field joined)"
		if [ -n "$joined" ] && grep -qsF "$(field public_key)" "$(user_home)/.ssh/authorized_keys" 2>/dev/null; then
			ok "This machine already joined Docktrine as $BOLD$joined$RESET."
			if [ "$WITH_GVISOR" = 1 ]; then
				check_nixos
				install_gvisor
			fi
			exit 0
		fi
		case "$HTTP_STATUS" in
		000 | 5*) die "Docktrine answered with an error (HTTP $HTTP_STATUS)." "${message:-Try again in a moment.}" ;;
		*) die "${message:-This join command is not valid (HTTP $HTTP_STATUS).}" \
			"Get a new one in Docktrine: Nodes > Add node." ;;
		esac
	fi
	NODE_NAME="$(field name)"
	SSH_USER="$(field ssh_user)"
	SSH_USER="${SSH_USER:-docktrine}"
	INGRESS_PORT="$(field ingress_port)"
	GATEWAY_KEY="$(field public_key)"
	NETWORK="$(field network)"
	NETWORK_CIDR="$(field network_cidr)"
	WG_IMAGE="$(field wg_image)"
	WG_ENDPOINT="$(field wg_endpoint)"
	if [ "$NETWORK" = 1 ] && { [ -z "$NETWORK_CIDR" ] || [ -z "$WG_IMAGE" ]; }; then
		die "Docktrine didn't say how to join its WireGuard network." "Is $DOCKTRINE_URL up to date?"
	fi
	[ -n "$GATEWAY_KEY" ] || die "Docktrine didn't send its SSH key." "Is $DOCKTRINE_URL a Docktrine server?"
}

# ---------------------------------------------------------------- nixos

is_nixos() {
	[ -e /etc/NIXOS ] || grep -qsx 'ID="\{0,1\}nixos"\{0,1\}' /etc/os-release
}

nixos_field() {
	sed -n "s/^$1=//p" "$NIXOS_NODE" 2>/dev/null | head -n 1
}

# check_nixos: NixOS is set up from its configuration, so what's missing
# there is for its owner to add. Nothing has changed yet when this stops.
check_nixos() {
	is_nixos || return 0
	local guide="Guide: https://github.com/Zeptile/docktrine/blob/main/deploy/README.md#nixos"
	if [ ! -r "$NIXOS_NODE" ]; then
		local lines=("  services.docktrine.node.enable = true;")
		[ "$WITH_GVISOR" = 0 ] || lines+=("  services.docktrine.node.gvisor.enable = true;")
		die "On NixOS, Docktrine's module sets the machine up, and it isn't on here." \
			"Add the flake github:Zeptile/docktrine/<your server's version> to your inputs, its nixosModules.node to your modules, and:" \
			"" "${lines[@]}" "" \
			"Then run nixos-rebuild switch, and this command again. Nothing was changed." "$guide"
	fi
	if [ "$WITH_GVISOR" = 1 ] && [ -z "$(nixos_field gvisor)" ]; then
		die "On NixOS, gVisor comes from Docktrine's module." \
			"Set services.docktrine.node.gvisor.enable = true; and run nixos-rebuild switch, then this again." "$guide"
	fi
	docker_ready || die "Docker isn't running." "Check: systemctl status docker"
}

docker_ready() {
	command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1
}

# ---------------------------------------------------------------- plan

show_plan() {
	printf '\n%sDocktrine node installer%s\n' "$BOLD" "$RESET"
	info "Docktrine: $DOCKTRINE_URL"
	info "Node:      ${NODE_NAME:-$HOSTNAME_FQDN} ($OS_NAME)"
	printf '\nThis will:\n'
	if docker_ready; then
		printf '  • use Docker %s, already installed\n' "$(docker version --format '{{.Server.Version}}' 2>/dev/null || echo '')"
	elif command -v docker >/dev/null 2>&1; then
		printf '  • start Docker, which is installed but not running\n'
	else
		printf '  • install Docker from get.docker.com\n'
	fi
	if [ "$WITH_GVISOR" = 1 ] && is_nixos; then
		printf '  • check that gVisor %s, from the NixOS module, runs here\n' "$(nixos_field gvisor)"
	elif [ "$WITH_GVISOR" = 1 ]; then
		printf '  • install gVisor %s, and add it to Docker as the runtime runsc\n' "$GVISOR_VERSION"
	fi
	if id "$SSH_USER" >/dev/null 2>&1; then
		printf '  • let Docktrine sign in as %s, an existing user, with its SSH key\n' "$SSH_USER"
	else
		printf '  • create a user %s that Docktrine signs in as with its SSH key\n' "$SSH_USER"
	fi
	printf '    %s(it joins the docker group, which can do anything a root user can)%s\n' "$DIM" "$RESET"
	if [ "$NETWORK" = 1 ]; then
		printf '  • run docktrine-wg, which dials out to the gateway (%s/udp) over WireGuard:\n' "$WG_ENDPOINT"
		printf '    %sDocktrine reaches this machine through it, so it needs no open port%s\n' "$DIM" "$RESET"
	fi
	printf '  • start the Docktrine ingress, a Traefik container, on port %s\n' "$INGRESS_PORT"
	if [ -n "$FIREWALL" ] && [ -n "$FIREWALL_SOURCES" ]; then
		printf '  • allow SSH and port %s from %s in %s\n' "$INGRESS_PORT" "$(firewall_sources_text)" "$FIREWALL_NAME"
	fi
	printf '\n'
	confirm "Continue?" || die "Cancelled. Nothing was changed."
	printf '\n'
}

# ---------------------------------------------------------------- docker

install_docker() {
	if docker_ready; then
		ok "Docker $(docker version --format '{{.Server.Version}}' 2>/dev/null) is running"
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

# ---------------------------------------------------------------- gvisor

# gvisor_ready: Docker has this release as its runtime runsc
gvisor_ready() {
	[ -x "$GVISOR_DIR/$GVISOR_VERSION/runsc" ] && [ "$(docker info --format '{{with index .Runtimes "runsc"}}{{.Path}}{{end}}' 2>/dev/null)" = "$GVISOR_DIR/$GVISOR_VERSION/runsc" ]
}

install_zstd() {
	if command -v apt-get >/dev/null 2>&1; then
		apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y zstd
	elif command -v dnf >/dev/null 2>&1; then
		dnf install -y zstd
	elif command -v yum >/dev/null 2>&1; then
		yum install -y zstd
	elif command -v zypper >/dev/null 2>&1; then
		zypper --non-interactive install zstd
	elif command -v pacman >/dev/null 2>&1; then
		pacman -S --noconfirm zstd
	elif command -v apk >/dev/null 2>&1; then
		apk add zstd
	else
		return 1
	fi
}

# gvisor_failed MESSAGE LINE...: gVisor is an extra, so a machine that's
# joining goes on without it
gvisor_failed() {
	[ "$ONLY_GVISOR" = 1 ] && die "$@"
	warn "$1"
	WARNINGS=$((WARNINGS + 1))
	shift
	local line
	for line in "$@"; do
		info "$line"
	done
	info "Everything else works without it. To try again: sudo bash install-node.sh --with-gvisor"
}

# install_gvisor: each release has a directory of its own, so containers that
# run keep the files they started with
install_gvisor() {
	local arch sum url dir tmp out
	arch="$(uname -m)"
	case "$arch" in
	x86_64) sum="$GVISOR_SHA512_x86_64" ;;
	aarch64) sum="$GVISOR_SHA512_aarch64" ;;
	*)
		gvisor_failed "gVisor doesn't run on $arch."
		return
		;;
	esac
	# gVisor refuses other sizes on arm64, but only when a container starts
	if [ "$(getconf PAGESIZE 2>/dev/null || echo 4096)" != 4096 ]; then
		gvisor_failed "gVisor needs a kernel with 4 KB memory pages, and this one has $(getconf PAGESIZE) bytes."
		return
	fi
	if is_nixos; then
		GVISOR_VERSION="$(nixos_field gvisor)"
	elif ! gvisor_ready; then
		if ! command -v zstd >/dev/null 2>&1 && ! run_logged "Installing zstd, to unpack gVisor" install_zstd; then
			gvisor_failed "zstd is missing and couldn't be installed." "Install it with your package manager. The log is in $LOG_FILE."
			return
		fi
		dir="$GVISOR_DIR/$GVISOR_VERSION"
		url="https://storage.googleapis.com/gvisor/releases/release/$GVISOR_VERSION/$arch/gvisor.tar.zstd"
		mkdir -p "$GVISOR_DIR"
		# Next to where it goes, so that moving it there is one step
		tmp="$(mktemp -d "$GVISOR_DIR/.new.XXXXXX")"
		if ! run_logged "Downloading gVisor $GVISOR_VERSION" curl -fsSL --connect-timeout 15 -o "$tmp/gvisor.tar.zstd" "$url"; then
			rm -rf "$tmp"
			gvisor_failed "Couldn't download gVisor from storage.googleapis.com." "See $LOG_FILE."
			return
		fi
		if ! printf '%s  %s\n' "$sum" "$tmp/gvisor.tar.zstd" | sha512sum -c - >>"$LOG_FILE" 2>&1; then
			rm -rf "$tmp"
			gvisor_failed "The gVisor download isn't the file it should be, so it wasn't installed." "$url"
			return
		fi
		mkdir "$tmp/files"
		if ! zstd -dcq "$tmp/gvisor.tar.zstd" | tar -xf - --no-same-owner -C "$tmp/files" 2>>"$LOG_FILE"; then
			rm -rf "$tmp"
			gvisor_failed "Couldn't unpack gVisor." "See $LOG_FILE."
			return
		fi
		chmod 755 "$tmp/files"
		rm -rf "$dir"
		mv "$tmp/files" "$dir"
		rm -rf "$tmp"

		# It adds itself to daemon.json and leaves the rest of it as it is;
		# Docker reads its runtimes again without a restart
		[ -f /etc/docker/daemon.json ] && cp -p /etc/docker/daemon.json /etc/docker/daemon.json.before-gvisor
		if ! "$dir/runsc" install --runtime=runsc >>"$LOG_FILE" 2>&1; then
			gvisor_failed "Couldn't add gVisor to /etc/docker/daemon.json." "See $LOG_FILE."
			return
		fi
		if [ -d /run/systemd/system ] && systemctl is-active --quiet docker 2>/dev/null; then
			systemctl reload docker >>"$LOG_FILE" 2>&1 || true
		else
			pkill -HUP -x dockerd >>"$LOG_FILE" 2>&1 || true
		fi
		local i
		for i in $(seq 1 20); do
			gvisor_ready && break
			sleep 0.5
		done
		if ! gvisor_ready; then
			gvisor_failed "gVisor is installed, but Docker doesn't list it." \
				"Restart Docker when its containers can be down for a moment: systemctl restart docker"
			return
		fi
	fi
	# Whether it runs here at all shows only by running something
	if ! out="$(docker run --rm --runtime=runsc --network none --read-only --cap-drop ALL \
		--security-opt no-new-privileges busybox:1.37 cat /proc/version 2>&1)" || [ "${out#*gvisor}" = "$out" ]; then
		printf '%s\n' "$out" >>"$LOG_FILE"
		gvisor_failed "gVisor is installed, but a container didn't start in it: $(printf '%s\n' "$out" | grep -m 1 -i error || printf '%s' "$out" | head -n 1)" \
			"If SELinux is on in Docker (selinux-enabled), that's the likely reason: gVisor doesn't support it." \
			"Docker still lists it, so take $(is_nixos && echo "services.docktrine.node.gvisor out of your configuration" || echo "runsc out of /etc/docker/daemon.json") unless you fix it."
		return
	fi
	ok "gVisor $GVISOR_VERSION is installed: apps can have sandbox: gvisor here"
}

# ---------------------------------------------------------------- ssh

user_home() {
	getent passwd "$SSH_USER" 2>/dev/null | cut -d: -f6
}

setup_user() {
	if ! id "$SSH_USER" >/dev/null 2>&1; then
		if command -v useradd >/dev/null 2>&1; then
			useradd --create-home --shell /bin/bash "$SSH_USER" >>"$LOG_FILE" 2>&1
		else
			adduser -D -s /bin/sh "$SSH_USER" >>"$LOG_FILE" 2>&1
		fi || die "Couldn't create the user $SSH_USER." "See $LOG_FILE."
		ok "Created user $SSH_USER"
	fi

	if ! id -nG "$SSH_USER" | tr ' ' '\n' | grep -qx docker; then
		getent group docker >/dev/null 2>&1 || groupadd docker >>"$LOG_FILE" 2>&1 || true
		usermod -aG docker "$SSH_USER" >>"$LOG_FILE" 2>&1 ||
			addgroup "$SSH_USER" docker >>"$LOG_FILE" 2>&1 ||
			die "Couldn't add $SSH_USER to the docker group." "See $LOG_FILE."
	fi

	local home group
	home="$(user_home)"
	group="$(id -gn "$SSH_USER")"
	[ -n "$home" ] || die "The user $SSH_USER has no home directory."
	mkdir -p "$home/.ssh"
	touch "$home/.ssh/authorized_keys"
	if ! grep -qsF "$GATEWAY_KEY" "$home/.ssh/authorized_keys"; then
		printf '%s\n' "$GATEWAY_KEY" >>"$home/.ssh/authorized_keys"
	fi
	chown -R "$SSH_USER:$group" "$home/.ssh"
	chmod 700 "$home/.ssh"
	chmod 600 "$home/.ssh/authorized_keys"
	# SELinux (Fedora, RHEL) refuses keys in files without the right label
	command -v restorecon >/dev/null 2>&1 && restorecon -R "$home/.ssh" >/dev/null 2>&1 || true
	ok "Docktrine can sign in as $SSH_USER (docker group, SSH key added)"
}

find_sshd() {
	SSHD="$(command -v sshd 2>/dev/null || true)"
	[ -n "$SSHD" ] || { [ -x /usr/sbin/sshd ] && SSHD=/usr/sbin/sshd; } || true
}

install_sshd() {
	if command -v apt-get >/dev/null 2>&1; then
		DEBIAN_FRONTEND=noninteractive apt-get install -y openssh-server
	elif command -v dnf >/dev/null 2>&1; then
		dnf install -y openssh-server
	elif command -v yum >/dev/null 2>&1; then
		yum install -y openssh-server
	elif command -v zypper >/dev/null 2>&1; then
		zypper --non-interactive install openssh-server
	elif command -v pacman >/dev/null 2>&1; then
		pacman -S --noconfirm openssh
	elif command -v apk >/dev/null 2>&1; then
		apk add openssh-server
	else
		return 1
	fi
}

# sshd_config: what sshd goes by, one setting per line, for Docktrine's user
# where it can tell. OpenSSH 10 writes the names as HostKey, older ones as
# hostkey: here they're always in lower case.
sshd_config() {
	{ "$SSHD" -T -C "user=$SSH_USER,host=docktrine,addr=127.0.0.1" 2>/dev/null || "$SSHD" -T 2>/dev/null || true; } |
		awk '{ name = $1; sub(/^[^ ]+/, ""); print tolower(name) $0 }'
}

# host_keys: the public keys sshd answers with, one per line. Its
# configuration says where they are; if it can't be read, they're looked for
# in the usual place.
host_keys() {
	local key found=""
	while read -r key; do
		if [ -r "$key.pub" ]; then
			awk 1 "$key.pub" # ends the line if the file doesn't
		else
			ssh-keygen -y -P "" -f "$key" 2>/dev/null </dev/null || continue
		fi
		found=1
	done < <(sshd_config | awk '$1 == "hostkey" { print $2 }')
	[ -n "$found" ] || awk 1 /etc/ssh/ssh_host_*_key.pub 2>/dev/null || true
}

setup_sshd() {
	find_sshd
	if [ -z "$SSHD" ]; then
		run_logged "Installing the SSH server" install_sshd ||
			die "There's no SSH server on this machine and it couldn't be installed." \
				"Install openssh-server, then run this again."
		find_sshd
		[ -n "$SSHD" ] || die "Installed openssh-server but can't find sshd."
	fi
	# sshd won't start without host keys (some images ship none)
	if [ -z "$(host_keys)" ]; then
		ssh-keygen -A >>"$LOG_FILE" 2>&1 || die "Couldn't create this machine's SSH host keys." "See $LOG_FILE."
	fi
	# Debian names the service ssh, others sshd; Ubuntu starts it from
	# ssh.socket on the first connection
	if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
		local unit active=""
		for unit in ssh.service sshd.service ssh.socket sshd.socket; do
			systemctl is-active --quiet "$unit" 2>/dev/null && active="$unit" && break
		done
		if [ -z "$active" ]; then
			systemctl enable --now ssh >>"$LOG_FILE" 2>&1 || systemctl enable --now sshd >>"$LOG_FILE" 2>&1 ||
				die "Couldn't start the SSH server." "Check: systemctl status ssh sshd  (log: $LOG_FILE)"
		fi
	elif ! pgrep -x sshd >/dev/null 2>&1; then
		start_service ssh
		pgrep -x sshd >/dev/null 2>&1 || start_service sshd
		if ! pgrep -x sshd >/dev/null 2>&1; then
			# No service manager (a container): start it ourselves
			mkdir -p /run/sshd
			"$SSHD" >>"$LOG_FILE" 2>&1 || die "Couldn't start the SSH server." "See $LOG_FILE."
		fi
	fi

	local config
	config="$(sshd_config)"
	SSH_PORT="$(printf '%s\n' "$config" | awk '$1 == "port" { print $2; exit }')"
	SSH_PORT="${SSH_PORT:-22}"

	# Settings that would lock Docktrine out, which this script doesn't
	# change on its own
	local allow_users allow_groups
	allow_users="$(printf '%s\n' "$config" | awk '$1 == "allowusers" { $1 = ""; print }')"
	allow_groups="$(printf '%s\n' "$config" | awk '$1 == "allowgroups" { $1 = ""; print }')"
	if [ -n "$allow_users" ] && ! printf '%s\n' $allow_users | grep -qx "$SSH_USER"; then
		warn "sshd only lets in: $allow_users"
		if is_nixos; then
			info "Add $SSH_USER to services.openssh.settings.AllowUsers and run nixos-rebuild switch, or Docktrine can't connect."
		else
			info "Add $SSH_USER to AllowUsers in /etc/ssh/sshd_config and reload sshd, or Docktrine can't connect."
		fi
	fi
	if [ -n "$allow_groups" ] && ! id -nG "$SSH_USER" | tr ' ' '\n' | grep -qxF -f <(printf '%s\n' $allow_groups); then
		warn "sshd only lets in the groups: $allow_groups"
		info "Add $SSH_USER to one of them, or Docktrine can't connect."
	fi
	if printf '%s\n' "$config" | grep -qx 'pubkeyauthentication no'; then
		warn "sshd has PubkeyAuthentication off, so Docktrine's key won't work."
		if is_nixos; then
			info "Take PubkeyAuthentication out of services.openssh.settings and run nixos-rebuild switch."
		else
			info "Set PubkeyAuthentication yes in /etc/ssh/sshd_config and reload sshd."
		fi
	fi
	ok "SSH server is listening on port $SSH_PORT"
}

# ---------------------------------------------------------------- firewall

# The gateway signs in over SSH and forwards app traffic to the ingress, so
# both ports must be open to it. Only a firewall that's already on is
# touched (turning one on over SSH can lock people out), and only for the
# gateway's address.

# detect_firewall: sets FIREWALL (ufw, ufw-docker, firewalld or empty),
# FIREWALL_NAME and FIREWALL_SOURCES
detect_firewall() {
	FIREWALL=""
	FIREWALL_NAME=""
	FIREWALL_SOURCES=""
	FIREWALL_UNDO=()
	[ "$NO_FIREWALL" -eq 1 ] && return 0
	# Over WireGuard the node dials out: nothing to let in
	[ "$NETWORK" = 1 ] && return 0
	# NixOS's firewall lets SSH in by default, and Docker's ports don't cross it
	is_nixos && return 0
	if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q '^Status: active'; then
		FIREWALL="ufw"
		FIREWALL_NAME="ufw"
		# ufw-docker filters published ports by their container port
		if grep -qs 'DOCKER-USER' /etc/ufw/after.rules; then
			FIREWALL="ufw-docker"
			FIREWALL_NAME="ufw (with ufw-docker)"
		fi
	elif command -v firewall-cmd >/dev/null 2>&1 && [ "$(firewall-cmd --state 2>/dev/null)" = running ]; then
		FIREWALL="firewalld"
		FIREWALL_NAME="firewalld"
	else
		return 0
	fi
	FIREWALL_SOURCES="$(gateway_sources)"
}

# gateway_sources: where Docktrine's connections come from, one per line.
# Empty if that's this machine, or it can't be worked out.
gateway_sources() {
	local from="$FIREWALL_FROM" host
	if [ -z "$from" ]; then
		host="${DOCKTRINE_URL#*://}"
		host="${host%%/*}"
		host="${host##*@}"
		case "$host" in
		\[*\]*) host="${host#[}"; host="${host%%]*}" ;;
		*:*:*) ;;
		*) host="${host%%:*}" ;;
		esac
		if is_ip "$host"; then
			from="$host"
		else
			from="$(getent ahosts "$host" 2>/dev/null | awk '{ print $1 }' | awk '!seen[$0]++')"
		fi
	fi
	local addr
	for addr in ${from//,/ }; do
		[ "$addr" = any ] && { echo any; return; }
		case "$addr" in 127.* | ::1 | ::ffff:127.*) continue ;; esac
		# The gateway runs on this machine: it doesn't cross the firewall
		local_addresses | grep -qxF "$addr" && continue
		echo "$addr"
	done
}

is_ip() {
	case "$1" in
	*:*) return 0 ;;
	*[!0-9./]*) return 1 ;;
	*.*.*.*) return 0 ;;
	esac
	return 1
}

firewall_sources_text() {
	printf '%s\n' "$FIREWALL_SOURCES" | paste -sd ' ' - | sed 's/ /, /g'
}

# open_port SOURCE PORT [CONTAINER_PORT]
open_port() {
	local src="$1" port="$2" inner="${3:-}" ufw_from=() family=ipv4 rich
	[ "$src" = any ] || ufw_from=(from "$src")
	case "$FIREWALL" in
	ufw | ufw-docker)
		if [ -n "$inner" ] && [ "$FIREWALL" = ufw-docker ]; then
			ufw route allow proto tcp "${ufw_from[@]}" to any port "$inner" comment 'docktrine ingress' >>"$LOG_FILE" 2>&1 || return 1
			FIREWALL_UNDO+=("ufw route delete allow proto tcp ${ufw_from[*]} to any port $inner")
		fi
		ufw allow proto tcp "${ufw_from[@]}" to any port "$port" comment 'docktrine' >>"$LOG_FILE" 2>&1 || return 1
		FIREWALL_UNDO+=("ufw delete allow proto tcp ${ufw_from[*]} to any port $port")
		;;
	firewalld)
		if [ "$src" = any ]; then
			firewall-cmd --permanent --add-port="$port/tcp" >>"$LOG_FILE" 2>&1 || return 1
			FIREWALL_UNDO+=("firewall-cmd --permanent --remove-port=$port/tcp")
		else
			case "$src" in *:*) family=ipv6 ;; esac
			rich="rule family=$family source address=$src port port=$port protocol=tcp accept"
			firewall-cmd --permanent --add-rich-rule="$rich" >>"$LOG_FILE" 2>&1 || return 1
			FIREWALL_UNDO+=("firewall-cmd --permanent --remove-rich-rule='$rich'")
		fi
		;;
	esac
}

setup_firewall() {
	if is_nixos && [ "$NETWORK" != 1 ] && [ "$NO_FIREWALL" -eq 0 ]; then
		[ -z "$FIREWALL_FROM" ] || info "--firewall-from does nothing on NixOS: its firewall is set in its configuration."
		if [ "$(nixos_field ssh)" = closed ]; then
			info "services.openssh.openFirewall is off. Docktrine signs in from ${FIREWALL_FROM:-the gateway}, so port $SSH_PORT must be open to it in networking.firewall."
		fi
	fi
	[ -n "$FIREWALL" ] || return 0
	if [ -z "$FIREWALL_SOURCES" ]; then
		if [ -z "$FIREWALL_FROM" ] && [ "$NO_FIREWALL" -eq 0 ]; then
			warn "$FIREWALL_NAME is on, but Docktrine's address couldn't be worked out, so no rules were added."
			WARNINGS=$((WARNINGS + 1))
			info "If the join can't reach this machine, run again with --firewall-from <gateway IP>."
		fi
		return 0
	fi
	step "Allowing Docktrine through $FIREWALL_NAME"
	local src failed=0
	while read -r src; do
		open_port "$src" "$SSH_PORT" || failed=1
		open_port "$src" "$INGRESS_PORT" 80 || failed=1
	done <<<"$FIREWALL_SOURCES"
	if [ "$FIREWALL" = firewalld ]; then
		firewall-cmd --reload >>"$LOG_FILE" 2>&1 || failed=1
		FIREWALL_UNDO+=("firewall-cmd --reload")
	fi
	if [ "$failed" -eq 1 ]; then
		warn "Some firewall rules couldn't be added: see $LOG_FILE"
		WARNINGS=$((WARNINGS + 1))
		return 0
	fi
	ok "$FIREWALL_NAME allows SSH ($SSH_PORT) and the ingress ($INGRESS_PORT) from $(firewall_sources_text)"
}

# ---------------------------------------------------------------- wireguard

WG_CONTAINER="docktrine-wg"

wg_agent() {
	docker exec -i "$WG_CONTAINER" docktrine-wg "$@"
}

# setup_wireguard: runs docktrine-wg (the agent keeps wg0 in this machine's
# network, and its key in a volume), checks the network's range against
# this machine's routes, and sets WG_KEY to the agent's public key
setup_wireguard() {
	[ "$NETWORK" = 1 ] || return 0
	local image state
	image="$(docker inspect -f '{{.Config.Image}}' "$WG_CONTAINER" 2>/dev/null || true)"
	state="$(docker inspect -f '{{.State.Status}}' "$WG_CONTAINER" 2>/dev/null || true)"
	if [ "$image" != "$WG_IMAGE" ] || [ "$state" != running ]; then
		if [ "$image" = "$WG_IMAGE" ]; then
			docker start "$WG_CONTAINER" >>"$LOG_FILE" 2>&1 || die "Couldn't start $WG_CONTAINER." "See $LOG_FILE."
		else
			if ! docker image inspect "$WG_IMAGE" >/dev/null 2>&1; then
				run_logged "Pulling $WG_IMAGE" docker pull "$WG_IMAGE" ||
					die "Couldn't pull $WG_IMAGE." "See $LOG_FILE."
			fi
			[ -n "$image" ] && docker rm -f "$WG_CONTAINER" >>"$LOG_FILE" 2>&1
			# /dev/net/tun is for wireguard-go, when the kernel has no WireGuard
			local tun=()
			[ -c /dev/net/tun ] && tun=(--device /dev/net/tun)
			# The limits Docktrine gives a node's agent (internal/wgnet/hub/docker.go)
			docker run -d --name "$WG_CONTAINER" --network host \
				--cap-drop ALL --cap-add NET_ADMIN --cap-add NET_RAW --security-opt no-new-privileges \
				--read-only --tmpfs /run:mode=755,size=1m \
				--restart unless-stopped --label docktrine.role=wg \
				--log-driver json-file --log-opt max-size=10m --log-opt max-file=3 \
				-v docktrine-wg-data:/var/lib/docktrine-wg "${tun[@]}" "$WG_IMAGE" >>"$LOG_FILE" 2>&1 ||
				die "Couldn't start $WG_CONTAINER." "See $LOG_FILE."
		fi
	fi
	local status="" i
	for i in $(seq 1 30); do
		status="$(wg_agent status 2>>"$LOG_FILE")" && break
		status=""
		sleep 0.5
	done
	[ -n "$status" ] || die "$WG_CONTAINER didn't answer." "Check: docker logs $WG_CONTAINER  (log: $LOG_FILE)"
	# An agent with a config is in use: this machine is a node already, or
	# the gateway itself. Going on would end in wg_cleanup, which cuts it off
	if printf '%s\n' "$status" | grep -q '"config_hash": *"[^"]'; then
		die "This machine is already on a WireGuard network of Docktrine's. Nothing was changed on it." \
			"If it's the gateway, or a node you still use, it can't join again." \
			"If it was removed from Docktrine while it was off, clear what's left and run this again:" \
			"  docker exec $WG_CONTAINER docktrine-wg down forget"
	fi
	WG_KEY="$(printf '%s\n' "$status" | grep -o '"public_key": *"[^"]*"' | head -n 1 | sed 's/.*"\([^"]*\)"$/\1/')"
	[ -n "$WG_KEY" ] || die "$WG_CONTAINER reported no key." "Check: docker logs $WG_CONTAINER"

	local overlaps
	overlaps="$(wg_agent overlaps "$NETWORK_CIDR" 2>>"$LOG_FILE" | tr -d ' \n')" ||
		die "$WG_CONTAINER couldn't read this machine's routes." "See $LOG_FILE."
	if [ "$overlaps" != '{"routes":[]}' ]; then
		wg_cleanup
		die "Docktrine's WireGuard network ($NETWORK_CIDR) clashes with networks this machine already reaches: $overlaps" \
			"Join without the network (get a command with --network=false), or remove the clashing route."
	fi
	ok "docktrine-wg is running (WireGuard key ${WG_KEY:0:8}…)"
}

# wg_apply: applies the config Docktrine sent (base64 JSON)
wg_apply() {
	local out
	if out="$(printf '%s' "$1" | base64 -d | wg_agent apply 2>&1)"; then
		printf '%s\n' "$out" >>"$LOG_FILE"
		ok "WireGuard is up; dialing the gateway at $WG_ENDPOINT"
	else
		printf '%s\n' "$out" >>"$LOG_FILE"
		warn "docktrine-wg couldn't apply its config: $out"
	fi
}

# wg_cleanup: takes wg0 and the agent down after a failed join, its key too:
# the next try makes another
wg_cleanup() {
	[ "$NETWORK" = 1 ] || return 0
	wg_agent down forget >>"$LOG_FILE" 2>&1 || true
	docker rm -f "$WG_CONTAINER" >>"$LOG_FILE" 2>&1 || true
}

# ---------------------------------------------------------------- join

# Addresses Docktrine can try, the one the default route uses first.
# Docker's bridges are left out: nothing outside this machine reaches them.
local_addresses() {
	{
		if command -v ip >/dev/null 2>&1; then
			ip -4 route get 1.1.1.1 2>/dev/null | awk '{ for (i = 1; i < NF; i++) if ($i == "src") print $(i + 1) }'
			ip -6 route get 2606:4700:4700::1111 2>/dev/null | awk '{ for (i = 1; i < NF; i++) if ($i == "src") print $(i + 1) }'
			ip -o addr show scope global 2>/dev/null |
				awk '$2 !~ /^(docker|br-|veth|cni|flannel|cali|virbr)/ { split($4, a, "/"); print a[1] }'
		else
			hostname -I 2>/dev/null | tr ' ' '\n'
		fi
	} | awk 'NF && !seen[$0]++'
}

# Tailscale SSH answers port 22 on this machine's Tailscale addresses
# itself, with its own host keys and no authorized_keys: Docktrine can't
# sign in there
tailscale_ssh_addresses() {
	command -v tailscale >/dev/null 2>&1 || return 0
	tailscale debug prefs 2>/dev/null | grep -Eq '"RunSSH": *true' || return 0
	tailscale ip 2>/dev/null || true
}

join() {
	local skip
	skip="$(tailscale_ssh_addresses)"
	local args=(
		--data-urlencode "hostname=$HOSTNAME_FQDN"
		--data-urlencode "os=$OS_NAME"
		--data-urlencode "ssh_port=$SSH_PORT"
	)
	[ -n "$ADDRESS" ] && args+=(--data-urlencode "preferred_address=$ADDRESS")
	local addr key
	while read -r addr; do
		[ -n "$addr" ] && args+=(--data-urlencode "skip_address=$addr")
	done <<<"$skip"
	while read -r addr; do
		printf '%s\n' "$skip" | grep -qxF "$addr" && continue
		args+=(--data-urlencode "address=$addr")
	done < <(local_addresses)
	while read -r key; do
		[ -n "$key" ] && args+=(--data-urlencode "host_key=$key")
	done < <(host_keys)
	local url="$DOCKTRINE_URL/api/join/$JOIN_TOKEN"
	if [ "$NETWORK" = 1 ]; then
		url="$url/network"
		args+=(--data-urlencode "public_key=$WG_KEY")
	fi

	printf '\n%sConnecting to Docktrine%s\n' "$BOLD" "$RESET"
	# Docktrine streams its progress, one line per event
	local line kind text result="" failure=""
	while IFS= read -r line; do
		kind="${line%% *}"
		text="${line#* }"
		case "$kind" in
		step) step "$text" ;;
		ok) ok "$text" ;;
		warn) warn "$text"; WARNINGS=$((WARNINGS + 1)) ;;
		info) info "$text" ;;
		config) wg_apply "$text" ;;
		joined) result="$text" ;;
		error) failure="$text" ;;
		error=*) failure="${line#error=}" ;;
		esac
	done < <(curl -sS -N -X POST -A "docktrine-node-installer" --connect-timeout 15 --max-time 900 \
		"${args[@]}" "$url" 2>&1 || echo "error Lost the connection to Docktrine before it finished.")

	if [ -n "$result" ]; then
		NODE_NAME="$result"
		return 0
	fi
	wg_cleanup
	die "${failure:-Docktrine stopped before this node was added.}" \
		"Fix what's above, then run the same command again: it picks up where it left off."
}

finish() {
	if [ "$WARNINGS" -gt 0 ]; then
		printf '\n%s%s! This machine joined Docktrine as %s, but needs attention: see above.%s\n\n' "$YELLOW" "$BOLD" "$NODE_NAME" "$RESET"
		printf 'Once fixed, check it on %s%s/#/nodes%s\n\n' "$CYAN" "$DOCKTRINE_URL" "$RESET"
		firewall_undo
		return
	fi
	printf '\n%s%s✓ This machine is now the Docktrine node %s.%s\n\n' "$GREEN" "$BOLD" "$NODE_NAME" "$RESET"
	printf 'Deploy to it with %snode: %s%s in docktrine.yaml, or launch an app on it from\n' "$BOLD" "$NODE_NAME" "$RESET"
	printf '%s%s/#/nodes%s\n\n' "$CYAN" "$DOCKTRINE_URL" "$RESET"
	firewall_undo
}

firewall_undo() {
	[ "${#FIREWALL_UNDO[@]}" -gt 0 ] || return 0
	info "Firewall rules added for Docktrine. To remove them later:"
	local cmd
	for cmd in "${FIREWALL_UNDO[@]}"; do
		info "  sudo $cmd"
	done
	printf '\n'
}

main() {
	set -euo pipefail
	WARNINGS=0
	setup_colors
	parse_args "$@"
	check_system
	if [ "$ONLY_GVISOR" = 1 ]; then
		check_nixos
		docker_ready || die "Docker isn't running on this machine, so it isn't a node yet." "Get a join command in Docktrine: Nodes > Add node."
		install_gvisor
		return
	fi
	fetch_join
	check_nixos
	detect_firewall
	show_plan
	install_docker
	[ "$WITH_GVISOR" = 0 ] || install_gvisor
	setup_user
	setup_sshd
	setup_firewall
	setup_wireguard
	join
	finish
}

main "$@"
