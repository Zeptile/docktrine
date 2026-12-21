#!/usr/bin/env bash
# The test bed of docs/roadmap/private-network.md ("What the test bed
# showed"): a gateway and two nodes with WireGuard, service addresses and
# firewall rules set by hand, no Docktrine.
#
#   lb/bench/private-network.sh all            # everything, about 12 minutes
#   lb/bench/private-network.sh up [FIREWALL]  # none (default), ufw, firewalld
#   lb/bench/private-network.sh caddy          # 1 and 2: addresses, reboot
#   lb/bench/private-network.sh rules          # 3: bridge rules, on this bed
#   lb/bench/private-network.sh agent          # the same by docktrine-wg, on
#                                              # a new bed (WG_IMAGE)
#   lb/bench/private-network.sh latency        # direct, same node, gateway
#   lb/bench/private-network.sh pool           # 4: subnets, 60 networks
#   lb/bench/private-network.sh down           # remove everything it made
#
# Each machine is two or three containers sharing one network namespace: a
# holder, docker:dind, and with firewalld its own unprivileged container.
# Everything is named pn-proof*. Needs Docker, the kernel's WireGuard, and
# LB (docktrine-lb) and traefik:v3.6 on this machine; `agent` needs jq and
# a docktrine-wg image built from this tree.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
LB="${LB:-ghcr.io/zeptile/docktrine-lb:v0.2.99}"
WG_IMAGE="${WG_IMAGE:-docktrine-wg:smoke}"
traefik=traefik:v3.6
p=pn-proof
img=pn-proof:bed
declare -A ip=([gw]=172.31.98.10 [n1]=172.31.98.21 [n2]=172.31.98.22)
declare -A wg=([gw]=10.88.0.1 [n1]=10.88.0.16 [n2]=10.88.0.17)
db=10.88.255.254    # the service "shop-db", on 5432 tcp and 5353 udp
other=10.88.255.253 # another one, same ports
failed=0

say() { printf '\n== %s\n' "$*"; }
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; failed=1; }
on() { docker exec -i "$p-$1" "${@:2}"; }
d() { docker exec -i "$p-$1" docker "${@:2}"; }
until_ok() { # until_ok SECONDS COMMAND...
	local end=$((SECONDS + $1))
	shift
	until "$@" >/dev/null 2>&1; do
		[ $SECONDS -lt $end ] || { echo "timed out: $*" >&2; return 1; }
		sleep 0.3
	done
}

# A container of the bed's image, with the helper as its command
helper() { echo "python3 /helper.py $*"; }

image() {
	docker build -q -t $img -f - "$here" >/dev/null <<-'DOCKER'
		FROM docker:dind
		RUN apk add --no-cache ufw firewalld dbus wireguard-tools-wg conntrack-tools python3 iproute2 curl
		# Alpine builds firewalld without the paths of iptables, which
		# Docker sends its rules through
		RUN sed -i -E -e 's|"ipv4(-restore)?": "no"|"ipv4\1": "/usr/sbin/iptables\1"|' \
			-e 's|"ipv6(-restore)?": "no"|"ipv6\1": "/usr/sbin/ip6tables\1"|' \
			-e 's|"eb(-restore)?": "no"|"eb\1": "/usr/sbin/ebtables\1"|' \
			/usr/lib/python3*/site-packages/firewall/config/__init__.py
		COPY private-network.py /helper.py
	DOCKER
	docker build -q -t pn-proof:app -f - "$here" >/dev/null <<-'DOCKER'
		FROM alpine:3.22
		RUN apk add --no-cache python3 iproute2
		COPY private-network.py /helper.py
	DOCKER
}

start_machine() { # start_machine NAME: the holder is running
	local m=$1 fw
	fw="$(cat "$here/../../dist/pn/firewall")"
	if [ "$fw" = firewalld ]; then
		docker rm -f "$p-$m-fw" >/dev/null 2>&1 || true
		docker run -d --name "$p-$m-fw" --network "container:$p-$m-net" --cap-add NET_ADMIN --cap-add NET_RAW \
			-v "$p-$m-dbus:/run/dbus" $img sh -c 'rm -f /run/dbus/*; dbus-uuidgen --ensure
			dbus-daemon --system --nofork --nopidfile & sleep 1; exec firewalld --nofork --nopid' >/dev/null
		until_ok 40 docker exec "$p-$m-fw" firewall-cmd --state
	fi
	if docker inspect "$p-$m" >/dev/null 2>&1; then
		docker start "$p-$m" >/dev/null
	else
		docker volume create "$p-$m" >/dev/null
		docker run -d --privileged --name "$p-$m" --network "container:$p-$m-net" \
			-v "$p-$m:/var/lib/docker" -v "$p-$m-dbus:/run/dbus" $img >/dev/null
	fi
	until_ok 60 d "$m" info
	# What the installer and the agent open on a gateway: the site, the
	# public routes and WireGuard. Nothing for the services.
	if [ "$fw" = ufw ]; then
		on "$m" sh -c 'ufw --force enable; for r in 51820/udp 80/tcp 5432/tcp 5353/udp; do ufw allow $r; done' >/dev/null
	elif [ "$fw" = firewalld ]; then
		firewalld_ports "$m"
	fi
}

firewalld_ports() {
	docker exec "$p-$1-fw" firewall-cmd -q --add-port=51820/udp --add-port=80/tcp --add-port=5432/tcp --add-port=5353/udp
}

wg_up() { # wg_up NAME: wg0, and on the gateway its service addresses
	local m=$1 key peers=""
	key="$(cat "$here/../../dist/pn/$m.key")"
	if [ "$m" = gw ]; then
		for n in n1 n2; do
			peers+=" peer $(cat "$here/../../dist/pn/$n.pub") allowed-ips ${wg[$n]}/32"
		done
	else
		peers=" peer $(cat "$here/../../dist/pn/gw.pub") allowed-ips 10.88.0.0/16 endpoint ${ip[gw]}:51820 persistent-keepalive 5"
	fi
	on "$m" sh -c "ip link add wg0 type wireguard && echo '$key' > /tmp/k &&
		wg set wg0 listen-port 51820 private-key /tmp/k $peers &&
		ip addr add ${wg[$m]}/16 dev wg0 && ip link set wg0 mtu 1420 up"
	}
tunnels() {
	until_ok 90 on n1 ping -c1 -W1 10.88.0.1
	until_ok 90 on n2 ping -c1 -W1 10.88.0.1
}
service_addresses() { on gw sh -c "ip addr add $db/32 dev wg0; ip addr add $other/32 dev wg0"; }

# reboot MACHINE: a new network namespace, so no wg0, addresses, sysctls or
# rules; Docker starts its containers again
reboot() {
	docker stop -t 5 "$p-$1" >/dev/null
	docker restart -t 0 "$p-$1-net" >/dev/null
	start_machine "$1"
}

up() {
	mkdir -p "$here/../../dist/pn"
	echo "${1:-none}" >"$here/../../dist/pn/firewall"
	say "A bed with firewall: ${1:-none}"
	image
	docker network create --subnet 172.31.98.0/24 $p >/dev/null
	local m
	for m in gw n1 n2; do
		docker run --rm $img sh -c 'k=$(wg genkey); echo $k; echo $k | wg pubkey' >"$here/../../dist/pn/keys"
		sed -n 1p "$here/../../dist/pn/keys" >"$here/../../dist/pn/$m.key"
		sed -n 2p "$here/../../dist/pn/keys" >"$here/../../dist/pn/$m.pub"
	done
	for m in gw n1 n2; do
		docker run -d --name "$p-$m-net" --hostname "$m" --network $p --ip "${ip[$m]}" alpine:3.22 sleep infinity >/dev/null
		start_machine $m
		docker save pn-proof:app | d $m load -q >/dev/null
	done
	docker save "$LB" | d gw load -q >/dev/null
	docker save $traefik | d n1 load -q >/dev/null
	for m in gw n1 n2; do wg_up $m; done
	tunnels
	echo "docker $(d gw version -f '{{.Server.Version}}'), iptables $(on gw iptables --version)"
	apps
	caddy_up
}

# The provider's node n2: two databases and a public one, published on the
# node's private address. The consumer's node n1: shop (allowed) and blog
# (not), each on its own network.
apps() {
	local a port=15432
	for a in db other public; do
		d n2 network create "docktrine-$a-prod" >/dev/null
		d n2 run -d --name $a --restart unless-stopped --network "docktrine-$a-prod" \
			-p "10.88.0.17:$port:9000" -p "10.88.0.17:$port:9000/udp" pn-proof:app $(helper serve $a) >/dev/null
		port=$((port + 1))
	done
	for a in shop blog; do
		for m in n1 gw n2; do
			d $m network create "docktrine-$a-prod" >/dev/null
			d $m run -d --name $a --restart unless-stopped --network "docktrine-$a-prod" pn-proof:app sleep infinity >/dev/null
		done
	done
}

caddy_up() {
	d gw run -d --name lb --restart unless-stopped --network host -v lb-data:/data -v lb-run:/run/docktrine-lb "$LB" >/dev/null
	until_ok 20 lb_admin config/
}
lb_admin() { on gw curl -sS --fail-with-body --unix-socket /var/lib/docker/volumes/lb-run/_data/admin.sock "http://lb/$1" "${@:2}"; }

# config MODE: specific (each service binds its address) or matched (one
# listener on the port, services told apart by local_ip; tcp only)
config() {
	python3 "$here/private-network.py" config "$1"
}
load() { config "$1" | lb_admin load -H 'Content-Type: application/json' --data-binary @-; }

# ask MACHINE CONTAINER PROTO ADDRESS PORT: who answers, or nothing
ask() { d "$1" exec "$2" $(helper ask "$3" "$4" "$5") 2>/dev/null || true; }
wants() { # wants NAME MACHINE CONTAINER PROTO ADDRESS PORT (NAME "" = refused)
	local got
	got="$(ask "${@:2}")"
	if [ "$got" = "$1" ]; then ok "$2/$3 -> $4 $5:$6: ${1:-refused}"; else bad "$2/$3 -> $4 $5:$6: got '${got:-nothing}', want '${1:-refused}'"; fi
}

down() {
	docker ps -aq --filter "name=^$p-" | xargs -r docker rm -fv >/dev/null
	docker volume ls -q --filter "name=^$p-" | xargs -r docker volume rm >/dev/null
	docker network rm $p >/dev/null 2>&1 || true
	rm -rf "$here/../../dist/pn"
}


# --- the rules -----------------------------------------------------------

# The gateway: PREROUTING redirects a service's address and port to the
# load balancer's port for it; the filter lets that port in from allowed
# members (wg0) and allowed bridges only, whatever address it was dialed on.
gateway_rules() {
	local shop
	shop="$(bridge gw shop)"
	on gw sh -e <<-EOF
		iptables -t nat -N PN-NAT 2>/dev/null || iptables -t nat -F PN-NAT
		iptables -t nat -A PN-NAT -d $db/32 -p tcp --dport 5432 -j REDIRECT --to-ports 20001
		iptables -t nat -A PN-NAT -d $db/32 -p udp --dport 5353 -j REDIRECT --to-ports 20001
		iptables -t nat -A PN-NAT -d $db/32 -p tcp --dport 3000 -j REDIRECT --to-ports 20001
		iptables -t nat -A PN-NAT -d $other/32 -p tcp --dport 5432 -j REDIRECT --to-ports 20002
		iptables -t nat -A PN-NAT -d $other/32 -p udp --dport 5353 -j REDIRECT --to-ports 20002
		iptables -N PN-IN 2>/dev/null || iptables -F PN-IN
		for from in "-i wg0 -s ${wg[n1]}/32" "-i $shop"; do
			iptables -A PN-IN \$from -p tcp --dport 20001 -m conntrack --ctstate DNAT -j ACCEPT
			iptables -A PN-IN \$from -p udp --dport 20001 -m conntrack --ctstate DNAT -j ACCEPT
		done
		iptables -A PN-IN -j DROP
		iptables -t nat -C PREROUTING -d 10.88.0.0/16 -j PN-NAT 2>/dev/null || iptables -t nat -I PREROUTING 1 -d 10.88.0.0/16 -j PN-NAT
		for proto in tcp udp; do
			iptables -C INPUT -p \$proto --dport 20000:24999 -j PN-IN 2>/dev/null || iptables -I INPUT 1 -p \$proto --dport 20000:24999 -j PN-IN
			# Containers here leave with the gateway's address, which the
			# provider's node lets in: keep them off its services' ports
			rule="DOCKER-USER ! -i wg0 -d ${wg[n2]} -p \$proto --dport 15432:15433 -j DROP"
			iptables -C \$rule 2>/dev/null || iptables -I \$rule
		done
	EOF
}

# A consumer's node: what containers send to the network's range passes
# only from an allowed bridge to that service, or to the gateway's own
# address (private routes). Nothing lists the services that exist: one
# made later is closed already.
node_rules() { # node_rules [no-link]
	local shop allow=""
	shop="$(bridge n1 shop)"
	[ "${1:-}" = no-link ] || allow="iptables -A PN-FWD -i $shop -d $db/32 -p tcp --dport 5432 -j RETURN
		iptables -A PN-FWD -i $shop -d $db/32 -p tcp --dport 3000 -j RETURN
		iptables -A PN-FWD -i $shop -d $db/32 -p udp --dport 5353 -j RETURN"
	on n1 sh -e <<-EOF
		iptables -N PN-FWD 2>/dev/null || iptables -F PN-FWD
		$allow
		iptables -A PN-FWD -d ${wg[gw]}/32 -j RETURN
		iptables -A PN-FWD -j DROP
		iptables -C DOCKER-USER ! -i wg0 -d 10.88.0.0/16 -j PN-FWD 2>/dev/null || iptables -I DOCKER-USER 1 ! -i wg0 -d 10.88.0.0/16 -j PN-FWD
	EOF
}

# The provider's node: its services' published ports are the gateway's
# alone, over wg0. DOCKER-USER sees them after Docker's DNAT, INPUT when
# docker-proxy answers.
provider_rules() {
	on n2 sh -e <<-EOF
		iptables -N PN-PUB 2>/dev/null || iptables -F PN-PUB
		iptables -A PN-PUB -i wg0 -s ${wg[gw]}/32 -j RETURN
		iptables -A PN-PUB -j DROP
		for chain in DOCKER-USER INPUT; do for proto in tcp udp; do for port in 15432 15433; do
			rule="\$chain -p \$proto -m conntrack --ctdir ORIGINAL --ctorigdst ${wg[n2]} --ctorigdstport \$port -j PN-PUB"
			iptables -C \$rule 2>/dev/null || iptables -I \$rule
		done; done; done
	EOF
}
bridge() { echo "br-$(d "$1" network inspect -f '{{slice .Id 0 12}}' "docktrine-$2-prod")"; }

all_rules() { gateway_rules; node_rules; provider_rules; }


# --- the chapters --------------------------------------------------------

site() { # site up|down
	local got=down
	[ "$(curl -s -m 2 "http://${ip[gw]}/")" = site ] && got=up
	if [ $got = "$1" ]; then ok "public site: $got"; else bad "public site: $got, want $1"; fi
}
everyone() { # both services and the public port, from the node's shop
	wants db n1 shop tcp $db 5432
	wants "$1" n1 shop tcp $other 5432
	wants public n1 shop tcp ${wg[gw]} 5432
	wants db n1 shop udp $db 5353
	wants "$1" n1 shop udp $other 5353
	wants public n1 shop udp ${wg[gw]} 5353
}

caddy() {
	say "Caddy binds each service's address on wg0"
	service_addresses
	load specific
	everyone other
	say "The gateway reboots, wg0 not there yet"
	reboot gw
	sleep 5
	site down
	d gw logs --tail 1 lb 2>&1 | grep -o 'listen [^"]*' || true
	wg_up gw
	service_addresses
	tunnels
	until_ok 60 curl -s -m 2 "http://${ip[gw]}/"
	say "A container on the gateway publishes 3000, and so does a service"
	d gw run -d --name squatter -p 3000:9000 pn-proof:app $(helper serve squatter) >/dev/null
	wants squatter n1 shop tcp $db 3000

	say "NAT: a port each, no address on wg0"
	on gw sh -c "ip addr del $db/32 dev wg0; ip addr del $other/32 dev wg0"
	load nat
	gateway_rules
	everyone ""
	wants db n1 shop tcp $db 3000
	d gw rm -fv squatter >/dev/null
	say "The gateway reboots, wg0 and the rules not there yet"
	reboot gw
	sleep 3
	site up
	wg_up gw
	gateway_rules
	tunnels
	everyone ""
}

refused_and_allowed() {
	local m
	for m in n1 gw; do # through wg0, and on the gateway itself
		wants db $m shop tcp $db 5432
		wants db $m shop udp $db 5353
		wants "" $m shop tcp $other 5432
		wants "" $m blog tcp $db 5432
		wants "" $m blog udp $db 5353
		wants public $m blog tcp ${wg[gw]} 5432
		wants "" $m shop tcp ${wg[gw]} 20001 # the port behind the address
		wants "" $m shop tcp ${ip[gw]} 20001
		wants "" $m shop udp ${ip[gw]} 20001
		wants "" $m shop tcp ${wg[n2]} 15432 # the node's published port
	done
	wants "" n2 blog tcp ${wg[n2]} 15432
	wants "" n2 blog udp ${wg[n2]} 15432
	wants "" n2 blog tcp "$(container_ip n2 db)" 9000 # another bridge
	[ -z "$(python3 "$here/private-network.py" ask tcp ${ip[gw]} 20001 2>/dev/null)" ] &&
		ok "outside -> gateway :20001: refused" || bad "outside reaches the gateway's :20001"
	site up
}
container_ip() { d "$1" inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$2"; }

rules() {
	local fw
	fw="$(cat "$here/../../dist/pn/firewall")"
	say "$fw: without rules (what they have to stop)"
	load nat
	wants db n2 blog tcp ${wg[n2]} 15432
	if [ "$fw" != none ]; then # the firewall is really on
		docker exec -d "$p-gw" python3 /helper.py serve closed
		sleep 1
		[ -z "$(python3 "$here/private-network.py" ask tcp ${ip[gw]} 9000 2>/dev/null)" ] &&
			ok "outside -> gateway :9000, not opened in $fw: refused" || bad "$fw isn't filtering"
	fi
	say "$fw: the rules"
	all_rules
	refused_and_allowed
	if [ "$fw" != none ]; then
		say "$fw: after a reload"
		for m in gw n1 n2; do
			if [ "$fw" = ufw ]; then on $m ufw reload >/dev/null; else docker exec "$p-$m-fw" firewall-cmd -q --reload; fi
		done
		# --reload drops what was only in the runtime config
		[ "$fw" = ufw ] || firewalld_ports gw
		sleep 3
		refused_and_allowed
	fi
	say "$fw: after dockerd restarts"
	for m in gw n1 n2; do restart_dockerd $m; done
	until_ok 60 curl -s -m 2 "http://${ip[gw]}/"
	on n1 iptables -S DOCKER-USER
	on gw iptables -t nat -S PREROUTING
	refused_and_allowed
	links
	same_node
	two_networks
}
restart_dockerd() { # the daemon alone: the namespace and its rules stay
	docker restart -t 10 "$p-$1" >/dev/null
	until_ok 60 d "$1" info
	sleep 1
}

# A revoked link cuts its open connection, on either side
links() {
	say "Revoking a link with a connection open"
	local side n
	for side in node gateway; do
		d n1 exec shop $(helper hold $db 5432) >"$here/../../dist/pn/hold" 2>/dev/null &
		sleep 2
		if [ $side = node ]; then node_rules no-link; else on gw iptables -D PN-IN -i wg0 -s ${wg[n1]}/32 -p tcp --dport 20001 -m conntrack --ctstate DNAT -j ACCEPT; fi
		sleep 0.3
		n=$(wc -l <"$here/../../dist/pn/hold")
		sleep 1
		if [ "$n" -gt 5 ] && [ "$n" = "$(wc -l <"$here/../../dist/pn/hold")" ]; then ok "$side: cut at once"; else bad "$side: still open"; fi
		wait $! || true
		all_rules
	done
}

# The provider's node: a service's address goes straight to the container
same_node() {
	say "Consumer and provider on one node, the gateway stopped"
	local shop dbbr to
	shop="$(bridge n2 shop)" dbbr="$(bridge n2 db)" to="$(container_ip n2 db)"
	on n2 sh -e <<-EOF
		iptables -t nat -N PN-NAT 2>/dev/null || iptables -t nat -F PN-NAT
		iptables -t nat -A PN-NAT -i $shop -d $db/32 -p tcp --dport 5432 -j DNAT --to-destination $to:9000
		iptables -t nat -C PREROUTING -d 10.88.0.0/16 -j PN-NAT 2>/dev/null || iptables -t nat -I PREROUTING 1 -d 10.88.0.0/16 -j PN-NAT
		iptables -N PN-FWD 2>/dev/null || iptables -F PN-FWD
		iptables -A PN-FWD -i $shop -o $dbbr -p tcp -m conntrack --ctorigdst $db --ctorigdstport 5432 -j ACCEPT
		iptables -A PN-FWD -d ${wg[gw]}/32 -j RETURN
		iptables -A PN-FWD -j DROP
		for jump in "-d 10.88.0.0/16" "-m conntrack --ctdir ORIGINAL --ctorigdst $db"; do
			iptables -C DOCKER-USER ! -i wg0 \$jump -j PN-FWD 2>/dev/null || iptables -I DOCKER-USER 1 ! -i wg0 \$jump -j PN-FWD
		done
	EOF
	d gw stop lb >/dev/null
	wants db n2 shop tcp $db 5432
	wants "" n2 blog tcp $db 5432
	d gw start lb >/dev/null
}

# A container on the shared network and its own: which bridge it leaves by,
# and what the shared one gives away
two_networks() {
	say "Containers on two networks (isolation off)"
	local prio
	d n1 network create docktrine >/dev/null 2>&1 || true
	for prio in 0 1; do
		d n1 rm -fv both >/dev/null 2>&1 || true
		d n1 create --name both --network docktrine pn-proof:app sleep infinity >/dev/null
		d n1 network connect --gw-priority $prio docktrine-shop-prod both
		d n1 start both >/dev/null
		if [ $prio = 0 ]; then wants "" n1 both tcp $db 5432; else wants db n1 both tcp $db 5432; fi
		echo "     gw-priority $prio on its own network"
	done
	d n1 rm -fv both >/dev/null
	d n2 network create docktrine >/dev/null 2>&1 || true
	d n2 network connect docktrine db
	d n2 network connect docktrine blog
	wants db n2 blog tcp db 9000
	echo "     (blog and db share the network 'docktrine': no rule sees it)"
	d n2 network disconnect docktrine db
	d n2 network disconnect docktrine blog
}

# Docker's nftables backend (29, opt-in) has no DOCKER-USER. The same chain
# jumped to from FORWARD, which netfilter still runs, does the job
nftables() {
	say "The consumer's node with dockerd --firewall-backend=nftables"
	docker rm -f "$p-n1" >/dev/null
	on n1-net sh -c 'ip link del wg0' 2>/dev/null || true
	docker restart -t 0 "$p-n1-net" >/dev/null
	docker run -d --privileged --name "$p-n1" --network "container:$p-n1-net" -v "$p-n1:/var/lib/docker" \
		$img dockerd --host=unix:///var/run/docker.sock --firewall-backend=nftables >/dev/null
	until_ok 60 d n1 info
	wg_up n1
	tunnels
	load nat
	gateway_rules
	d n1 info -f '{{json .FirewallBackend}}'
	if on n1 iptables -S DOCKER-USER >/dev/null 2>&1; then bad "DOCKER-USER is there"; else ok "no DOCKER-USER"; fi
	wants public n1 blog tcp ${wg[gw]} 5432
	on n1 iptables -N DOCKER-USER # stands in for the parent the agent would pick
	on n1 iptables -I FORWARD 1 -j DOCKER-USER
	node_rules
	wants db n1 shop tcp $db 5432
	wants "" n1 shop tcp $other 5432
	node_rules no-link
	wants "" n1 shop tcp $db 5432
	on n1 iptables -S FORWARD
}

latency() {
	say "Latency, 1-byte round trips on one connection"
	[ -n "$(ask n2 shop tcp $db 5432)" ] || { load nat; all_rules; }
	same_node >/dev/null
	until_ok 20 curl -s -m 2 "http://${ip[gw]}/"
	probe() { printf '%-52s' "$1"; d "$2" exec "$3" $(helper latency "$4" "$5"); }
	probe "container to container, one bridge" n2 db "$(container_ip n2 db)" 9000
	probe "service, same node, straight to the container" n2 shop $db 5432
	on n2 iptables -t nat -F PN-NAT
	on n2 iptables -I PN-FWD 1 -d $db/32 -j RETURN
	on gw iptables -I PN-IN 1 -i wg0 -p tcp --dport 20001 -j ACCEPT
	probe "service, same node, through the gateway" n2 shop $db 5432
	probe "service, two nodes, through the gateway" n1 shop $db 5432
	probe "a private route today (10.88.0.1:5432), two nodes" n1 shop ${wg[gw]} 5432
	all_rules
}

pool() {
	local i n t
	say "Docker's default pool"
	n=0
	while d n1 network create "fill-$n" >/dev/null 2>"$here/../../dist/pn/err"; do n=$((n + 1)); done
	echo "$(d n1 network ls -q --filter driver=bridge | wc -l) bridge networks, then: $(cat "$here/../../dist/pn/err")"
	d n1 network ls -q --filter name=fill- | xargs docker exec "$p-n1" docker network rm >/dev/null
	say "Subnets that clash, asked for by hand"
	for i in 172.31.98.0/26 10.88.1.0/26 172.17.0.0/26; do
		if d n1 network create --subnet $i clash >/dev/null 2>"$here/../../dist/pn/err"; then
			echo "$i: Docker makes it, though the host has a route there"
			d n1 network rm clash >/dev/null
		else echo "$i: $(cat "$here/../../dist/pn/err")"; fi
	done

	say "An ingress on 60 networks (10.89.0.0/16 in /26)"
	d n1 network create docktrine >/dev/null 2>&1 || true
	ingress --network docktrine
	for i in $(seq 0 59); do
		d n1 network create --subnet "10.89.$((i / 4)).$((i % 4 * 64))/26" "docktrine-a$i-prod" >/dev/null
		d n1 run -d --name "a$i" --network "docktrine-a$i-prod" --label traefik.enable=true \
			--label "traefik.http.routers.a$i.rule=Host(\`a$i.test\`)" --label "traefik.docker.network=docktrine-a$i-prod" \
			--label "traefik.http.services.a$i.loadbalancer.server.port=9000" pn-proof:app $(helper web "a$i") >/dev/null
	done
	join 0
	until_ok 20 routed 0
	say "One connection from outside while 59 more networks are joined"
	for n in "" "--gw-priority -1"; do
		for i in $(seq 1 59); do d n1 network disconnect "docktrine-a$i-prod" ingress 2>/dev/null || true; done
		python3 "$here/private-network.py" keepalive ${ip[n1]}:8080 a0.test 15 >"$here/../../dist/pn/keep" &
		sleep 1
		t=$(date +%s%N)
		for i in $(seq 1 59); do join $i $n; done
		echo "joined in $((($(date +%s%N) - t) / 1000000)) ms ${n:-(default priority)}"
		wait $!
		cat "$here/../../dist/pn/keep"
	done
	all_routed
	say "The ingress restarts, then is made again with its 60 networks"
	t=$(date +%s%N)
	d n1 restart -t 1 ingress >/dev/null
	until_ok 60 all_routed_quiet
	echo "restart to all 60 answering: $((($(date +%s%N) - t) / 1000000)) ms"
	d n1 rm -fv ingress >/dev/null
	n="--network name=docktrine,gw-priority=1"
	for i in $(seq 0 59); do n+=" --network docktrine-a$i-prod"; done
	t=$(date +%s%N)
	ingress $n
	until_ok 60 all_routed_quiet
	echo "new container to all 60 answering: $((($(date +%s%N) - t) / 1000000)) ms"
	printf 'a0:  '; python3 "$here/private-network.py" keepalive ${ip[n1]}:8080 a0.test 3
	printf 'a59: '; python3 "$here/private-network.py" keepalive ${ip[n1]}:8080 a59.test 3
	d n1 stats --no-stream --format 'ingress: {{.MemUsage}}' ingress
	on n1 sh -c 'echo "iptables rules on the node: $(iptables-save | grep -c "^-A")"'
	d n1 exec ingress sh -c 'ip route | head -1'
}
ingress() { # ingress NETWORK-FLAGS...
	d n1 run -d --name ingress "$@" -p 8080:80 -v /var/run/docker.sock:/var/run/docker.sock:ro $traefik \
		--providers.docker=true --providers.docker.exposedbydefault=false --entrypoints.web.address=:80 >/dev/null
}
join() { d n1 network connect "${@:2}" "docktrine-a$1-prod" ingress; }
routed() { [ "$(curl -s -m 2 -H "Host: a$1.test" "http://${ip[n1]}:8080/")" = "a$1" ]; }
all_routed_quiet() { local i; for i in $(seq 0 59); do routed "$i" || return 1; done; }
all_routed() { if until_ok 20 all_routed_quiet; then ok "60 apps answer through the ingress"; else bad "not all 60 apps answer"; fi; }

# The rules as the agent applies them: internal/wgnet's golden files, with
# this bed's keys, bridges and endpoint. Not on a bed that ran `rules`.
agent_apply() { # agent_apply MACHINE GOLDEN [JQ-FILTER]
	local pub="$here/../../dist/pn"
	sed -e "s|hJ2ZbQx1Jm3GIxv0W5f2b5mtDnN9a0nPpQ1yW3bWtBk=|$(cat "$pub/gw.pub")|" \
		-e "s|Wl0tIt9rG6YQ1k6p4X0b4f8xQ3aPpH8a1y0nE2c9nWY=|$(cat "$pub/n1.pub")|" \
		-e "s|q9n4k1mZ8eV6r2tY0uI3oP5aS7dF9gH1jK3lZ5xC7vA=|$(cat "$pub/n2.pub")|" \
		-e "s|wg.example.com|${ip[gw]}|" -e "s|br-shop|$(bridge "$1" shop)|" \
		"$here/../../internal/wgnet/testdata/$2.golden.json" | jq "${3:-.}" |
		docker exec -i "$p-$1-wg" docktrine-wg apply >"$pub/applied" || { cat "$pub/applied"; bad "$1: apply"; }
}
agent() {
	local fw="${1:-none}" m side n
	down
	up "$fw"
	load agent
	for m in gw n1 n2; do
		docker volume create "$p-$m-wg" >/dev/null
		docker run --rm -i -v "$p-$m-wg:/s" alpine:3.22 sh -c 'umask 077; cat >/s/private.key' <"$here/../../dist/pn/$m.key"
		docker run -d --name "$p-$m-wg" --network "container:$p-$m-net" --cap-add NET_ADMIN \
			-v "$p-$m-wg:/var/lib/docktrine-wg" "$WG_IMAGE" >/dev/null
	done
	sleep 1
	say "$fw: before the agent's rules (what they have to stop)"
	wants db n2 blog tcp ${wg[n2]} 15432
	say "$fw: the agent's rules"
	agent_apply gw gateway-services
	agent_apply n1 node-consumer
	agent_apply n2 node-provider
	tunnels
	refused_and_allowed
	if [ "$fw" != none ]; then
		say "$fw: after a reload"
		for m in gw n1 n2; do
			if [ "$fw" = ufw ]; then on $m ufw reload >/dev/null; else docker exec "$p-$m-fw" firewall-cmd -q --reload; fi
		done
		[ "$fw" = ufw ] || firewalld_ports gw
		sleep 3
		refused_and_allowed
	fi
	say "$fw: after dockerd restarts"
	for m in gw n1 n2; do restart_dockerd $m; done
	until_ok 60 curl -s -m 2 "http://${ip[gw]}/"
	refused_and_allowed
	say "$fw: revoking a link with a connection open"
	for side in node gateway; do
		d n1 exec shop $(helper hold $db 5432) >"$here/../../dist/pn/hold" 2>/dev/null &
		sleep 2
		if [ $side = node ]; then agent_apply n1 node-consumer '.firewall[].rules |= map(select(.[0:2] != ["-i", "'"$(bridge n1 shop)"'"]))'
		else agent_apply gw gateway-services '.firewall[].rules |= map(select(index("10.88.0.16/32") | not))'; fi
		n=$(wc -l <"$here/../../dist/pn/hold")
		sleep 1
		if [ "$n" -gt 5 ] && [ "$n" = "$(wc -l <"$here/../../dist/pn/hold")" ]; then ok "$side: cut at once"; else bad "$side: still open"; fi
		wait $! || true
		wants "" n1 shop udp $db 5353
		agent_apply gw gateway-services
		agent_apply n1 node-consumer
		wants db n1 shop udp $db 5353
	done
}

all() {
	local fw
	down
	trap down EXIT
	for fw in none ufw firewalld; do
		up $fw
		[ $fw != none ] || caddy
		rules
		if [ $fw = none ]; then latency; pool; nftables; fi
		down
	done
}

"${@:-all}"
exit $failed
