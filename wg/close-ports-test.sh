#!/usr/bin/env bash
# Tests closing a node's own ports to its containers, with real containers on
# three throwaway nodes side by side: no firewall, ufw and firewalld. Each is
# Docker in a container (docker:dind) that this script starts and removes. It
# touches nothing else on this machine.
#
#   wg/close-ports-test.sh            # builds docktrine-wg:close-ports first
#   wg/close-ports-test.sh IMAGE      # tests an image that already exists
#   FIREWALLS="ufw" wg/close-ports-test.sh IMAGE     # on one of them
#
# On each, containers try what listens on the node by every address it has,
# before the ports are closed and after: what's declared, DNS, what other
# apps publish and private services go on, the rest doesn't. Then the agent
# restarts, the firewall reloads, a trial runs out, and `down` cleans up.
#
# The containers' names start with NAME (docktrine-close-ports).
set -euo pipefail
cd "$(dirname "$0")/.."

name="${NAME:-docktrine-close-ports}"
bed="$name-bed"
busybox=busybox:1.37

# --- one node ---------------------------------------------------------------

check_node() { # check_node FIREWALL IMAGE
	local fw=$1 image=$2 node="$name-$1" failed=0
	on() { docker exec -i "$node" "$@"; }
	d() { docker exec -i "$node" docker "$@"; }
	ok() { echo "ok   $fw: $*"; }
	bad() { echo "FAIL $fw: $*"; failed=1; }
	until_ok() { # until_ok SECONDS COMMAND...
		local end=$((SECONDS + $1))
		shift
		until "$@" >/dev/null 2>&1; do
			[ $SECONDS -lt $end ] || { echo "$fw: timed out: $*" >&2; return 1; }
			sleep 0.3
		done
	}
	user_bridge() { # firewalld lets it reach the node; a reload forgets it
		docker exec "$node-fw" firewall-cmd -q --zone=public --add-interface=br-lan
		docker exec "$node-fw" firewall-cmd -q --zone=public --add-port=9200/tcp
	}
	agent() { d exec -i agent docktrine-wg "$@"; }

	# The network namespace is a container's of its own: firewalld has to be
	# up in it before Docker is
	docker run -d --name "$node-net" --sysctl net.ipv6.conf.all.disable_ipv6=0 "$bed" sleep infinity >/dev/null
	if [ "$fw" = firewalld ]; then
		docker run -d --name "$node-fw" --network "container:$node-net" --cap-add NET_ADMIN --cap-add NET_RAW \
			-v "$node-dbus:/run/dbus" "$bed" sh -c 'rm -f /run/dbus/*; dbus-uuidgen --ensure
			dbus-daemon --system --nofork --nopidfile & sleep 1; exec firewalld --nofork --nopid' >/dev/null
		until_ok 40 docker exec "$node-fw" firewall-cmd --state
	fi
	docker run -d --privileged --name "$node" --network "container:$node-net" -e DOCKER_TLS_CERTDIR= \
		-v "$node-dbus:/run/dbus" "$bed" >/dev/null
	until_ok 60 d info
	docker save "$image" "$busybox" | d load -q >/dev/null

	local ip
	ip="$(on ip -4 -o route get 1.1.1.1 | sed 's/.* src \([0-9.]*\).*/\1/')"
	# The node's resolver is the node itself
	on sh -c "dnsmasq --no-resolv --no-hosts --bind-dynamic --except-interface=lo --address=/name.test/192.0.2.7 &&
		echo nameserver $ip >/tmp/resolv && cat /tmp/resolv >/etc/resolv.conf"
	# A cloud's metadata, on a machine of its own
	on sh -ec 'ip netns add cloud; ip link add cloud0 type veth peer name eth0 netns cloud
		ip addr add 169.254.169.1/24 dev cloud0; ip link set cloud0 up
		ip -n cloud addr add 169.254.169.254/24 dev eth0; ip -n cloud link set eth0 up; ip -n cloud link set lo up
		ip netns exec cloud dnsmasq --no-resolv --no-hosts --address=/name.test/192.0.2.8 --pid-file=/run/cloud.pid
		mkdir -p /tmp/cloud; echo keys >/tmp/cloud/index.html
		ip netns exec cloud busybox-extras httpd -p 80 -h /tmp/cloud'
	# A bridge of the user's own, that Docker has nothing to do with
	on sh -ec 'ip link add br-lan type bridge; ip addr add 192.168.77.1/24 dev br-lan; ip link set br-lan up
		ip netns add lan; ip link add lan0 type veth peer name eth0 netns lan
		ip link set lan0 master br-lan up; ip -n lan addr add 192.168.77.2/24 dev eth0; ip -n lan link set eth0 up'
	if [ "$fw" = ufw ]; then
		on sh -c 'ufw --force enable; for r in 9100/tcp 9200/tcp 9300/tcp 8125/udp 8443/tcp 53 20000:20001/tcp; do ufw allow $r; done' >/dev/null
	elif [ "$fw" = firewalld ]; then
		user_bridge
	fi

	# host NAME COMMAND...: something on the node itself; app NAME NETWORK
	host() { d run -d --name "$1" --network host "$busybox" "${@:2}" >/dev/null; }
	app() { d run -d --name "$1" --network "$2" "${@:3}" "$busybox" sh -c 'echo "$HOSTNAME" >/tmp/index.html; exec httpd -f -p 80 -h /tmp' >/dev/null; }
	host exporter httpd -f -p 9100
	host other httpd -f -p 9200
	host stream nc -l -l -p 9300 -e cat
	host statsd udpsvd 0.0.0.0 8125 cat
	host balancer httpd -f -p 8443
	# The load balancer's ports for two private services, 20000 linked
	host linked httpd -f -p 20000
	host unlinked httpd -f -p 20001
	d network create --ipv6 --subnet 172.30.1.0/24 --subnet fd30:1::/64 shop >/dev/null
	d network create --subnet 172.30.2.0/24 blog >/dev/null
	d network create --subnet 172.30.3.0/24 -o com.docker.network.bridge.name=named0 named >/dev/null
	d network create --subnet 172.30.4.0/24 own >/dev/null
	app shop shop -p 8081:80
	app blog blog -p 8082:80
	app named named
	app own own
	app plain bridge
	bridge() { echo "br-$(d network inspect -f '{{.Id}}' "$1" | cut -c1-12)"; }

	# Any answer counts, a 404 too
	reaches() { d exec "$1" sh -c "wget -T2 -q -O- 'http://$2/' 2>&1 && echo answered || true" | grep -qE 'answered|server returned error'; }
	# By the bridge's address: udpsvd answers from there, whatever was dialed
	udp() { [ "$(d exec "$1" sh -c "echo hi | nc -u -w1 $2 $3" 2>/dev/null)" = hi ]; }
	names() { d exec "$1" nslookup -type=a name.test "${@:2}" 2>/dev/null | grep -q '192.0.2.[78]'; }
	# Each in the background, so that the timeouts of what's closed don't
	# add up
	local results
	results="$(mktemp -d)"
	wants() { # wants yes|no WHAT COMMAND...
		local want=$1 what=$2
		shift 2
		(
			got=no
			if "$@" >/dev/null; then got=yes; fi
			if [ $got = "$want" ]; then ok "$what: $want"; else bad "$what: $got, not $want"; fi >"$results/$BASHPID"
		) &
	}
	settle() {
		wait
		cat "${results:?}"/*
		if grep -q ^FAIL "${results:?}"/*; then failed=1; fi
		rm -f "${results:?}"/*
	}
	always() { # What closing never changes
		wants yes "$1: shop -> a port another app publishes" reaches shop "$ip:8082"
		wants yes "$1: shop -> outside" reaches shop "$outside"
		wants yes "$1: the node -> a container" on curl -sf -m2 http://172.30.1.2/
		wants yes "$1: outside -> a published port" docker exec "$name-outside" wget -T2 -q -O- "http://$ip:8081/"
		wants yes "$1: the user's bridge -> the node" on ip netns exec lan curl -s -m2 "http://192.168.77.1:9200/"
		wants yes "$1: DNS on docker0" names plain
		wants yes "$1: DNS on another network" names shop
		wants yes "$1: DNS on another network, asked directly" names blog "$ip"
		wants yes "$1: DNS at the metadata's address" names shop 169.254.169.254
		wants yes "$1: ping" d exec blog ping -c1 -W2 "$ip"
		wants yes "$1: the private service it's linked to" reaches shop 10.88.255.254:5432
		wants no "$1: one it isn't" reaches shop 10.88.255.253:5432
		wants no "$1: another app's link" reaches blog 10.88.255.254:5432
	}
	closed() { # What it cuts off, and what's let through
		wants yes "$1: declared" reaches shop "$ip:9100"
		wants yes "$1: declared, by the bridge's address" reaches shop 172.30.1.1:9100
		wants yes "$1: declared, udp" udp shop 172.30.1.1 8125
		wants yes "$1: the load balancer's port" reaches blog "$ip:8443"
		wants yes "$1: Docktrine's own network" reaches own "$ip:9200"
		wants no "$1: not declared" reaches shop "$ip:9200"
		wants no "$1: not declared, IPv6" reaches shop "[fd30:1::1]:9200"
		wants no "$1: not declared, by the network's address" reaches shop 10.88.0.1:9200
		wants no "$1: another app's port" reaches blog "$ip:9100"
		wants no "$1: another app's udp port" udp blog 172.30.2.1 8125
		wants no "$1: a bridge with a name of its own" reaches named "$ip:9100"
		wants no "$1: docker0" reaches plain "$ip:9100"
		wants no "$1: a private service's port on the load balancer" reaches shop "$ip:20000"
		wants no "$1: a port published on its own network" reaches shop "$ip:8081"
		wants no "$1: metadata" reaches shop 169.254.169.254
		wants yes "$1: declared, IPv6" reaches shop "[fd30:1::1]:9100"
	}

	# --- open: the chains of the services alone ---
	# Docker in this node gives containers no AppArmor profile, so on an Ubuntu
	# host its own for /usr/bin/wg would apply, which keeps wg from the agent's
	# config. A real node has Docker's instead (as in node-ports-test.sh)
	printf 'FROM %s\nRUN mv /usr/bin/wg /usr/local/bin/wg\n' "$image" | d build -q -t agent - >/dev/null
	d run -d --name agent --network host --cap-drop ALL --cap-add NET_ADMIN --cap-add NET_RAW --cap-add NET_BIND_SERVICE \
		--read-only --tmpfs /run -v agent:/var/lib/docktrine-wg agent >/dev/null
	until_ok 10 agent status
	local shop own
	shop="$(bridge shop)" own="$(bridge own)"
	config() { # config [NODE_PORTS]
		local jump='["-p","tcp","--dport","20000:20999"]' via='"-m","conntrack","--ctstate","DNAT","--ctorigdst"' more=""
		[ -z "${1:-}" ] || more=",\"node_ports\":$1"
		cat <<-JSON
			{"interface":{"name":"wg0","address":"10.88.0.1/16","mtu":1420},"peers":[],
			"firewall":[
			{"name":"DOCKTRINE-WG-SVC-TCP","from":"INPUT","jump":$jump,"rules":[
				["-i","$shop","-p","tcp","--dport","20000",$via,"10.88.255.254","-j","ACCEPT"],
				["-p","tcp","--dport","20000","-j","DROP"],["-p","tcp","--dport","20001","-j","DROP"]]},
			{"name":"DOCKTRINE-WG-SVC-NAT","table":"nat","from":"PREROUTING","jump":["-d","10.88.0.0/16"],"rules":[
				["-d","10.88.255.254/32","-p","tcp","--dport","5432","-j","REDIRECT","--to-ports","20000"],
				["-d","10.88.255.253/32","-p","tcp","--dport","5432","-j","REDIRECT","--to-ports","20001"]]}]$more}
		JSON
	}
	ports() { # ports [TRIAL]
		echo "{\"trial\":${1:-0},\"declared\":[{\"bridge\":\"$shop\",\"protocol\":\"tcp\",\"port\":9100},{\"bridge\":\"$shop\",\"protocol\":\"udp\",\"port\":8125}],
			\"public\":[{\"protocol\":\"tcp\",\"port\":8443}],\"except\":[\"$own\"]}"
	}
	config | agent apply >/dev/null
	always open
	wants yes "open: shop -> the node" reaches shop "$ip:9200"
	wants yes "open: named -> the node" reaches named "$ip:9100"
	wants yes "open: udp" udp blog 172.30.2.1 8125
	wants yes "open: IPv6" reaches shop "[fd30:1::1]:9200"
	# ufw refuses this one by itself
	[ "$fw" = ufw ] || wants yes "open: a port published on its own network" reaches shop "$ip:8081"
	wants yes "open: metadata" reaches shop 169.254.169.254
	settle

	# One each way that's open while the ports close: the container's to the
	# node is cut, the node's to a container isn't
	d run -d --name talk --network blog "$busybox" sh -c "while echo x; do sleep 0.5; done | nc $ip 9300" >/dev/null
	d run -d --name listen --network blog "$busybox" nc -l -p 7000 -e cat >/dev/null
	docker exec -d "$node" sh -c "while echo x; do sleep 0.5; done | nc \$(docker inspect -f '{{.NetworkSettings.Networks.blog.IPAddress}}' listen) 7000 >/tmp/heard"
	until_ok 10 sh -c "docker exec $node docker logs talk | grep -q x && docker exec $node grep -q x /tmp/heard"

	# --- closed ---
	config "$(ports)" | agent apply >/dev/null
	sleep 1
	local said heard
	said="$(d logs talk | wc -l)" heard="$(on cat /tmp/heard | wc -l)"
	# A network made since: the wildcard has it before the agent looks
	d network create --subnet 172.30.5.0/24 late >/dev/null
	app late late
	wants no "closed: a network made since" reaches late "$ip:9100"
	always closed
	closed closed
	settle
	if [ "$(d logs talk | wc -l)" -le $((said + 1)) ]; then ok "a container's open connection is cut"; else bad "a container's open connection goes on"; fi
	if [ "$(on cat /tmp/heard | wc -l)" -gt "$heard" ]; then ok "the node's open connection goes on"; else bad "the node's open connection is cut"; fi
	if [ "$(agent status </dev/null | jq -r .node_ports)" = closed ]; then ok "status: closed"; else bad "status: $(agent status </dev/null)"; fi
	if config "$(ports)" | agent apply | jq -e '.changed == []' >/dev/null; then ok "applied again, nothing changes"; else bad "applied again, it changes something"; fi
	# What the report gets
	docker exec -d "$node" docker exec blog sh -c "while :; do wget -T1 -q -O- http://$ip:9100/; wget -T1 -q -O- http://$ip:9999/; done"
	docker exec -d "$node" docker exec shop sh -c "while :; do wget -T1 -q -O- http://$ip:9100/; sleep 0.3; done"
	local sample
	sample="$(agent sample 4 </dev/null)"
	if jq -e --arg ip "$ip" '([.refused[] | select(.client | startswith("172.30.2.")) | [.protocol, .address, .port]] | unique | contains([["tcp", $ip, 9100]]))
		and all(.refused[]; .port != 9999)
		and any(.node[]; .port == 9100 and (.client | startswith("172.30.1."))) and .resolvers == [$ip]' <<<"$sample" >/dev/null; then
		ok "the sample has what's refused"
	else
		bad "the sample: $(jq -c '{node,refused,resolvers}' <<<"$sample")"
	fi

	# --- a named network, a restart of the agent, a reload of the firewall ---
	d network create --subnet 172.30.6.0/24 -o com.docker.network.bridge.name=apps6 named6 >/dev/null
	app named6 named6
	d restart -t 1 agent >/dev/null
	case $fw in
	ufw) on ufw reload >/dev/null ;;
	firewalld)
		docker exec "$node-fw" firewall-cmd -q --reload
		user_bridge
		;;
	esac
	sleep 3
	wants no "restarted: a named network made since" reaches named6 "$ip:9100"
	always restarted
	closed restarted
	settle

	# --- open again, then a trial that nobody ends ---
	config | agent apply >/dev/null
	wants yes "open again" reaches blog "$ip:9100"
	wants yes "open again: metadata" reaches blog 169.254.169.254
	settle
	config "$(ports 8)" | agent apply >/dev/null
	wants no "on trial" reaches blog "$ip:9100"
	settle
	if [ "$(agent status </dev/null | jq -r .node_ports)" = trial ]; then ok "status: trial"; else bad "status: $(agent status </dev/null)"; fi
	d restart -t 1 agent >/dev/null
	until_ok 15 sh -c "docker exec $node docker exec agent docktrine-wg status | grep -q '\"node_ports\": \"open\"'"
	wants yes "the trial is over" reaches blog "$ip:9100"
	wants yes "the trial is over, metadata" reaches blog 169.254.169.254
	settle

	config "$(ports)" | agent apply >/dev/null
	agent down </dev/null >/dev/null
	if on sh -c 'iptables-save; ip6tables-save' | grep DOCKTRINE; then bad "down leaves rules"; else ok "down leaves nothing"; fi
	return $failed
}

if [ "${1:-}" = --node ]; then
	outside="$2"
	check_node "$3" "$4"
	exit
fi

# --- all of them ------------------------------------------------------------

image="${1:-}"
firewalls="${FIREWALLS:-none ufw firewalld}"
if [ -z "$image" ]; then
	image=docktrine-wg:close-ports
	docker build -q -f wg/Dockerfile -t "$image" .
fi
cleanup() {
	for f in $firewalls; do
		docker rm -fv "$name-$f" "$name-$f-fw" "$name-$f-net" >/dev/null 2>&1 || true
		docker volume rm "$name-$f-dbus" >/dev/null 2>&1 || true
	done
	docker rm -fv "$name-outside" >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup
docker build -q -t "$bed" - >/dev/null <<'DOCKER'
FROM docker:dind
RUN apk add --no-cache ufw firewalld dbus dnsmasq iproute2 curl busybox-extras
# Alpine builds firewalld without the paths of iptables, which Docker sends
# its rules through
RUN sed -i -E -e 's|"ipv4(-restore)?": "no"|"ipv4\1": "/usr/sbin/iptables\1"|' \
	-e 's|"ipv6(-restore)?": "no"|"ipv6\1": "/usr/sbin/ip6tables\1"|' \
	-e 's|"eb(-restore)?": "no"|"eb\1": "/usr/sbin/ebtables\1"|' \
	/usr/lib/python3*/site-packages/firewall/config/__init__.py
DOCKER
docker image inspect "$busybox" >/dev/null 2>&1 || docker pull -q "$busybox"
# The internet, as far as the nodes can tell
docker run -d --name "$name-outside" "$busybox" sh -c 'echo outside >/tmp/index.html; exec httpd -f -p 80 -h /tmp' >/dev/null
outside="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name-outside")"
pids=()
for f in $firewalls; do
	"$0" --node "$outside" "$f" "$image" &
	pids+=($!)
done
failed=0
for p in "${pids[@]}"; do wait "$p" || failed=1; done
if [ $failed != 0 ]; then
	echo "Something failed"
	exit 1
fi
echo "All passed"
