#!/usr/bin/env bash
#
# Docktrine node installer
#
# Turns this machine into a Docktrine node: installs Docker if needed,
# creates the user Docktrine signs in as, then connects the node to your
# Docktrine server, which records it and starts its ingress.
#
# Get the command for a new node from Docktrine (Servers > Add server, or
# `docktrine servers join`). It looks like:
#
#   curl -fsSL https://docktrine.example.com/join/dkj_... | sudo bash
#
# Or run this file yourself:
#
#   sudo bash install-node.sh --url https://docktrine.example.com --token dkj_...
#
# Run it again any time: every step is skipped when it's already done.

# Filled in when Docktrine serves this script for a join
DOCKTRINE_URL=""
JOIN_TOKEN=""

SSH_USER="docktrine"
LOG_FILE="/var/log/docktrine-node-install.log"

usage() {
	cat <<'EOF'
Usage: sudo bash install-node.sh --url <docktrine url> --token <join token> [options]

Turns this machine into a Docktrine node.

Options:
  --url URL         Your Docktrine server, e.g. https://docktrine.example.com
  --token TOKEN     The join token (dkj_...) from Servers > Add server
  --address ADDR    Address Docktrine should reach this node at, if it can't
                    work it out (e.g. a private IP or a DNS name)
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
	while [ $# -gt 0 ]; do
		case "$1" in
		--url) DOCKTRINE_URL="${2:-}"; shift 2 ;;
		--url=*) DOCKTRINE_URL="${1#*=}"; shift ;;
		--token) JOIN_TOKEN="${2:-}"; shift 2 ;;
		--token=*) JOIN_TOKEN="${1#*=}"; shift ;;
		--address) ADDRESS="${2:-}"; shift 2 ;;
		--address=*) ADDRESS="${1#*=}"; shift ;;
		-y | --yes) ASSUME_YES=1; shift ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "Unknown option: $1" ;;
		esac
	done
	DOCKTRINE_URL="${DOCKTRINE_URL%/}"
	if [ -z "$DOCKTRINE_URL" ] || [ -z "$JOIN_TOKEN" ]; then
		usage >&2
		die "Missing --url or --token." \
			"Copy the full command from Docktrine: Servers > Add server."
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
			ok "This machine already joined Docktrine as $BOLD$joined$RESET. Nothing to do."
			exit 0
		fi
		case "$HTTP_STATUS" in
		000 | 5*) die "Docktrine answered with an error (HTTP $HTTP_STATUS)." "${message:-Try again in a moment.}" ;;
		*) die "${message:-This join command is not valid (HTTP $HTTP_STATUS).}" \
			"Get a new one in Docktrine: Servers > Add server." ;;
		esac
	fi
	NODE_NAME="$(field name)"
	SSH_USER="$(field ssh_user)"
	SSH_USER="${SSH_USER:-docktrine}"
	INGRESS_PORT="$(field ingress_port)"
	GATEWAY_KEY="$(field public_key)"
	[ -n "$GATEWAY_KEY" ] || die "Docktrine didn't send its SSH key." "Is $DOCKTRINE_URL a Docktrine server?"
}

docker_ready() {
	command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1
}

# ---------------------------------------------------------------- plan

show_plan() {
	printf '\n%sDocktrine node installer%s\n' "$BOLD" "$RESET"
	info "Server:  $DOCKTRINE_URL"
	info "Node:    ${NODE_NAME:-$HOSTNAME_FQDN} ($OS_NAME)"
	printf '\nThis will:\n'
	if docker_ready; then
		printf '  • use Docker %s, already installed\n' "$(docker version --format '{{.Server.Version}}' 2>/dev/null || echo '')"
	elif command -v docker >/dev/null 2>&1; then
		printf '  • start Docker, which is installed but not running\n'
	else
		printf '  • install Docker from get.docker.com\n'
	fi
	if id "$SSH_USER" >/dev/null 2>&1; then
		printf '  • let Docktrine sign in as %s, an existing user, with its SSH key\n' "$SSH_USER"
	else
		printf '  • create a user %s that Docktrine signs in as with its SSH key\n' "$SSH_USER"
	fi
	printf '    %s(it joins the docker group, which can do anything a root user can)%s\n' "$DIM" "$RESET"
	printf '  • start the Docktrine ingress, a Traefik container, on port %s\n\n' "$INGRESS_PORT"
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
	if ! ls /etc/ssh/ssh_host_*_key.pub >/dev/null 2>&1; then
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
	config="$("$SSHD" -T -C "user=$SSH_USER,host=docktrine,addr=127.0.0.1" 2>/dev/null || "$SSHD" -T 2>/dev/null || true)"
	SSH_PORT="$(printf '%s\n' "$config" | awk '$1 == "port" { print $2; exit }')"
	SSH_PORT="${SSH_PORT:-22}"

	# Settings that would lock Docktrine out, which this script doesn't
	# change on its own
	local allow_users allow_groups
	allow_users="$(printf '%s\n' "$config" | awk '$1 == "allowusers" { $1 = ""; print }')"
	allow_groups="$(printf '%s\n' "$config" | awk '$1 == "allowgroups" { $1 = ""; print }')"
	if [ -n "$allow_users" ] && ! printf '%s\n' $allow_users | grep -qx "$SSH_USER"; then
		warn "sshd only lets in: $allow_users"
		info "Add $SSH_USER to AllowUsers in /etc/ssh/sshd_config and reload sshd, or Docktrine can't connect."
	fi
	if [ -n "$allow_groups" ] && ! id -nG "$SSH_USER" | tr ' ' '\n' | grep -qxF -f <(printf '%s\n' $allow_groups); then
		warn "sshd only lets in the groups: $allow_groups"
		info "Add $SSH_USER to one of them, or Docktrine can't connect."
	fi
	if printf '%s\n' "$config" | grep -qx 'pubkeyauthentication no'; then
		warn "sshd has PubkeyAuthentication off, so Docktrine's key won't work."
		info "Set PubkeyAuthentication yes in /etc/ssh/sshd_config and reload sshd."
	fi
	ok "SSH server is listening on port $SSH_PORT"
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

join() {
	local args=(
		--data-urlencode "hostname=$HOSTNAME_FQDN"
		--data-urlencode "os=$OS_NAME"
		--data-urlencode "ssh_port=$SSH_PORT"
	)
	[ -n "$ADDRESS" ] && args+=(--data-urlencode "preferred_address=$ADDRESS")
	local addr key
	while read -r addr; do
		args+=(--data-urlencode "address=$addr")
	done < <(local_addresses)
	for key in /etc/ssh/ssh_host_*_key.pub; do
		[ -r "$key" ] && args+=(--data-urlencode "host_key=$(cat "$key")")
	done

	printf '\n%sConnecting to Docktrine%s\n' "$BOLD" "$RESET"
	# Docktrine streams its progress, one line per event
	local line kind text result="" failure=""
	WARNINGS=0
	while IFS= read -r line; do
		kind="${line%% *}"
		text="${line#* }"
		case "$kind" in
		step) step "$text" ;;
		ok) ok "$text" ;;
		warn) warn "$text"; WARNINGS=$((WARNINGS + 1)) ;;
		info) info "$text" ;;
		joined) result="$text" ;;
		error) failure="$text" ;;
		error=*) failure="${line#error=}" ;;
		esac
	done < <(curl -sS -N -X POST -A "docktrine-node-installer" --connect-timeout 15 --max-time 900 \
		"${args[@]}" "$DOCKTRINE_URL/api/join/$JOIN_TOKEN" 2>&1 || echo "error Lost the connection to Docktrine before it finished.")

	if [ -n "$result" ]; then
		NODE_NAME="$result"
		return 0
	fi
	die "${failure:-Docktrine stopped before this node was added.}" \
		"Fix what's above, then run the same command again: it picks up where it left off."
}

finish() {
	if [ "$WARNINGS" -gt 0 ]; then
		printf '\n%s%s! This machine joined Docktrine as %s, but needs attention: see above.%s\n\n' "$YELLOW" "$BOLD" "$NODE_NAME" "$RESET"
		printf 'Once fixed, check it on %s%s/#/servers%s\n\n' "$CYAN" "$DOCKTRINE_URL" "$RESET"
		return
	fi
	printf '\n%s%s✓ This machine is now the Docktrine node %s.%s\n\n' "$GREEN" "$BOLD" "$NODE_NAME" "$RESET"
	printf 'Deploy to it with %snode: %s%s in docktrine.yaml, or launch an app on it from\n' "$BOLD" "$NODE_NAME" "$RESET"
	printf '%s%s/#/servers%s\n\n' "$CYAN" "$DOCKTRINE_URL" "$RESET"
}

main() {
	set -euo pipefail
	setup_colors
	parse_args "$@"
	check_system
	fetch_join
	show_plan
	install_docker
	setup_user
	setup_sshd
	join
	finish
}

main "$@"
