#!/usr/bin/env bash
# Smoke test for the docktrine-wg image. Needs Docker, jq and the host's
# wireguard module (`modprobe wireguard`; containers can't load it). Touches
# nothing but the containers, volumes and network it creates (all named
# wg-smoke-*): each agent shares the network namespace of a stand-in "host"
# container, as it shares the real host's on a gateway or node, so the
# machine running the test keeps its own network as it is.
#
#   wg/smoke-test.sh                 # builds docktrine-wg:smoke first
#   wg/smoke-test.sh IMAGE           # tests an image that already exists
#
# It checks that:
#   - the agent makes its key on first start and keeps it
#   - apply makes wg0, its peers and its firewall chains, and applying the
#     same config again changes nothing
#   - a node handshakes with the gateway, which reports its endpoint and
#     traffic, and reaches it over the tunnel
#   - the gateway forwards wg0 to wg0 only from Docktrine's address
#   - a node opens only the load balancer's and Docktrine's ports on the
#     gateway, and the gateway's own connections get their replies
#   - an allowed bridge opens a private service by its address, through the
#     gateway; its neighbour, the node itself, other services and the port
#     behind the address are refused, and revoking cuts an open connection
#   - the network's DNS answers devices for the names they may see, over
#     udp and tcp, passes other names on, and gives nodes and machines
#     outside the tunnel nothing; a taken port 53 and a dead upstream
#   - the interface outlives the container, and a new container on the same
#     volume carries on with the same key and config
#   - the daemon puts back a peer removed by hand
#   - wireguard-go takes over when asked to (no kernel module)
#   - down removes the interface and the chains
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
image="${1:-}"
alpine=alpine:3.22

p=wg-smoke
net=$p-net

cleanup() {
	docker rm -f $p-d1 $p-d2 $p-out $p-shop $p-blog $p-app $p-gw $p-gwhost $p-a $p-ahost $p-b $p-bhost >/dev/null 2>&1 || true
	docker volume rm $p-gw $p-a $p-b >/dev/null 2>&1 || true
	docker network rm $net $p-shop $p-blog >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() {
	echo "FAIL: $*" >&2
	for c in $p-gw $p-a $p-b; do
		echo "--- $c" >&2
		docker logs --tail 20 $c >&2 2>&1 || true
	done
	exit 1
}
pass() { echo "ok   $*"; }

if [ -z "$image" ]; then
	image=docktrine-wg:smoke
	docker build -q -f "$here/Dockerfile" -t "$image" "$here/.." >/dev/null
fi
echo "image: $image ($(docker run --rm "$image" version))"

cleanup
docker network create $net >/dev/null

# A "host": a network namespace that outlives the agent's container. The
# gateway's has forwarding on, as Docker turns it on on a real gateway.
start_host() {
	docker run -d --name "$1" --hostname "$1" --network $net --cap-add NET_ADMIN \
		--sysctl net.ipv6.conf.all.disable_ipv6=0 --sysctl net.ipv6.conf.lo.disable_ipv6=0 \
		--sysctl net.ipv4.ip_forward="$2" "$alpine" sleep infinity >/dev/null
}
# The agent, in its host's namespace, with the limits Docktrine runs it with
# (internal/wgnet/hub/docker.go)
start_agent() {
	local name=$1 host=$2
	shift 2
	# NET_BIND_SERVICE is only the gateway's, for the network's DNS
	local dns=()
	[ "$name" != $p-gw ] || dns=(--cap-add NET_BIND_SERVICE)
	docker run -d --name "$name" --network container:"$host" \
		--cap-drop ALL --cap-add NET_ADMIN --cap-add NET_RAW "${dns[@]}" --security-opt no-new-privileges \
		--read-only --tmpfs /run:mode=755,size=1m \
		-e DOCKTRINE_WG_INTERVAL=2s -v "$name":/var/lib/docktrine-wg "$@" "$image" >/dev/null
}
# Runs a command in a host's namespace (as root on that host would)
on() { docker exec "$@"; }
agent() { docker exec -i "$@"; }
pubkey() { agent "$1" docktrine-wg status | sed -n 's/.*"public_key": "\(.*\)".*/\1/p' | head -1; }

start_host $p-gwhost 1
start_host $p-ahost 1
start_host $p-bhost 0
start_agent $p-gw $p-gwhost
start_agent $p-a $p-ahost
# Node B runs wireguard-go, as on a host whose kernel has no WireGuard
start_agent $p-b $p-bhost --device /dev/net/tun -e DOCKTRINE_WG_USERSPACE=1

# 1. Keys
sleep 1
gw=$(pubkey $p-gw)
a=$(pubkey $p-a)
b=$(pubkey $p-b)
[ ${#gw} = 44 ] && [ ${#a} = 44 ] && [ ${#b} = 44 ] || fail "no public keys: '$gw' '$a' '$b'"
docker restart $p-a >/dev/null
[ "$(pubkey $p-a)" = "$a" ] || fail "the key changed across a restart"
agent $p-a stat -c %a /var/lib/docktrine-wg/private.key | grep -qx 600 || fail "private.key isn't 0600"
pass "keys made on first start and kept (private.key 0600)"
agent $p-gw docktrine-wg status | grep -q '"mode": ""' || fail "an interface before any config"
pass "no interface before the first config"

# The limits, from inside. NET_BIND_SERVICE is bit 10, NET_ADMIN 12, NET_RAW 13
caps() { agent "$1" sed -n 's/^CapBnd:\t0*//p' /proc/1/status; }
[ "$(caps $p-gw) $(caps $p-a)" = "3400 3000" ] || fail "capabilities: $(caps $p-gw) and $(caps $p-a)"
agent $p-a grep -q '^NoNewPrivs:.1' /proc/1/status || fail "node A: new privileges allowed"
agent $p-a sh -c 'echo x >/usr/bin/x' 2>/dev/null && fail "node A: the agent's filesystem is writable"
pass "limits: only the network's capabilities, no new privileges, read-only"
# iptables-legacy needs NET_RAW and a place for its lock. Without either the
# agent would take a host with legacy rules for one without
if on $p-ahost sh -c 'apk add -q iptables-legacy >/dev/null 2>&1; iptables-legacy -N SMOKE' 2>/dev/null; then
	agent $p-a iptables-legacy -w 5 -S SMOKE >/dev/null || fail "node A: the agent can't read the host's legacy rules"
	on $p-ahost iptables-legacy -X SMOKE
	pass "node A: the agent reads the host's legacy rules"
else
	echo "skip legacy rules: this kernel has no iptables-legacy"
fi

# 2. Configs, shaped as internal/wgnet renders them. A fake Docktrine peer
# (.2) on the gateway shows the forward rule.
docktrine_key=$(agent $p-gw sh -c 'wg genkey | wg pubkey')
# The gateway's is the golden file Docktrine's own rendering is tested
# against, with this run's keys.
gw_config=$(sed -e "s|c2y8w6K2ErrYQ0n5O9a6M8QZ2+Ve4r9oYw7nFQm3mXI=|$docktrine_key|" \
	-e "s|Wl0tIt9rG6YQ1k6p4X0b4f8xQ3aPpH8a1y0nE2c9nWY=|$a|" \
	-e "s|q9n4k1mZ8eV6r2tY0uI3oP5aS7dF9gH1jK3lZ5xC7vA=|$b|" \
	"$here/../internal/wgnet/testdata/gateway-serving.golden.json")
# As Docker makes it on a real gateway
agent $p-gw sh -c 'iptables -N DOCKER-USER && iptables -A FORWARD -j DOCKER-USER'
node_config() {
	cat <<EOF
{"interface":{"name":"wg0","address":"$1/16","mtu":1420},
 "peers":[{"public_key":"$gw","allowed_ips":["10.88.0.0/16"],"endpoint":"$p-gwhost:51820","persistent_keepalive":5}],
 "firewall":[{"name":"DOCKTRINE-WG-INPUT","from":"INPUT","jump":["-i","wg0"],
   "rules":[["-s","10.88.0.2/32","-p","tcp","--dport","22","-j","ACCEPT"],
            ["-s","10.88.0.1/32","-p","tcp","--dport","8080","-j","ACCEPT"],
            ["-m","conntrack","--ctstate","ESTABLISHED,RELATED","-j","ACCEPT"],["-j","DROP"]]},
  {"name":"DOCKTRINE-WG-DOCKER","from":"DOCKER-USER","jump":["-i","wg0"],
   "rules":[["-m","conntrack","--ctstate","ESTABLISHED,RELATED","-j","RETURN"],["-j","DROP"]]}]}
EOF
}

out=$(echo "$gw_config" | agent $p-gw docktrine-wg apply) || fail "gateway: apply refused: $out"
grep -q '"interface wg0 (kernel)"' <<<"$out" || fail "gateway: no kernel interface: $out"
grep -q '"chain DOCKTRINE-WG-FORWARD"' <<<"$out" || fail "gateway: chain not made: $out"
pass "gateway: wg0 (kernel), peers and forward chain applied"
out=$(echo "$gw_config" | agent $p-gw docktrine-wg apply)
grep -q '"changed": \[\]' <<<"$out" || fail "gateway: applying again changed something: $out"
pass "gateway: the same config again changes nothing"

out=$(node_config 10.88.0.16 | agent $p-a docktrine-wg apply) || fail "node A: apply refused: $out"
grep -q 'DOCKER-USER isn.t there yet' <<<"$out" || fail "node A: no warning for the missing DOCKER-USER: $out"
pass "node A: applied; DOCKER-USER missing is a warning, not an error"
out=$(node_config 10.88.0.17 | agent $p-b docktrine-wg apply) || fail "node B: apply refused: $out"
grep -q '"interface wg0 (wireguard-go)"' <<<"$out" || fail "node B: not wireguard-go: $out"
pass "node B: applied with wireguard-go"

# 3. Handshakes, endpoints, reachability
for n in $(seq 1 30); do
	on $p-ahost ping -c1 -W1 10.88.0.1 >/dev/null 2>&1 && on $p-bhost ping -c1 -W1 10.88.0.1 >/dev/null 2>&1 && break
	[ "$n" = 30 ] && fail "nodes can't reach the gateway over the tunnel"
done
pass "nodes A and B reach the gateway at 10.88.0.1"
st=$(agent $p-gw docktrine-wg status)
a_ip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" $p-ahost)
grep -q "\"endpoint\": \"$a_ip:" <<<"$st" || fail "gateway doesn't report node A's endpoint ($a_ip): $st"
[ "$(grep -c '"latest_handshake": [1-9]' <<<"$st")" = 2 ] || fail "gateway: want 2 handshakes: $st"
grep -q '"mode": "kernel"' <<<"$st" && grep -q '"listen_port": 51820' <<<"$st" || fail "gateway status: $st"
pass "gateway reports both handshakes, node A's endpoint ($a_ip) and traffic"

# 4. Hub and spoke: node to node is dropped at the gateway
on $p-ahost ping -c1 -W2 10.88.0.17 >/dev/null 2>&1 && fail "node A reached node B through the gateway"
drops=$(agent $p-gw iptables -vnL DOCKTRINE-WG-FORWARD | awk '$3 == "DROP" {print $1}')
[ "${drops:-0}" -gt 0 ] || fail "the forward chain didn't drop node A's packet"
agent $p-gw iptables -S FORWARD | grep -q -- '-A FORWARD -i wg0 -o wg0 -j DOCKTRINE-WG-FORWARD' || fail "no jump in FORWARD"
pass "node A can't reach node B through the gateway (dropped by DOCKTRINE-WG-FORWARD)"
agent $p-a iptables -S DOCKTRINE-WG-INPUT | grep -q -- '--dport 22' || fail "node A: no input chain"
pass "node A: input chain in place"

# What a node can open on the gateway: the load balancer's and Docktrine's
# ports, not SSH or anything else
for port in 22 80 443 3000 5432 8080; do
	docker exec -d $p-gwhost nc -lk -p $port -e echo "gateway $port"
done
docker exec -d $p-ahost nc -lk -p 9000 -e echo "node 9000"
opens() { on "$1" nc -w 2 "$2" "$3" </dev/null 2>/dev/null | grep -q "$4"; }
sleep 1
for port in 80 443 3000 5432; do
	opens $p-ahost 10.88.0.1 $port "gateway $port" || fail "node A can't open the gateway's port $port"
done
for port in 22 8080; do
	opens $p-gwhost 127.0.0.1 $port "gateway $port" || fail "nothing listens on the gateway's $port: the next check would prove nothing"
	opens $p-ahost 10.88.0.1 $port gateway && fail "node A opened the gateway's port $port over the tunnel"
done
pass "node A opens 80, 443, 3000 and 5432 on the gateway, not 22 or 8080"
# Not through the node's own chain, which lets in only Docktrine and the ingress
agent $p-a iptables -I INPUT 1 -i wg0 -p tcp --dport 9000 -j ACCEPT
opens $p-gwhost 10.88.0.16 9000 "node 9000" || fail "the gateway can't open a port on node A (its replies are dropped)"
agent $p-a iptables -D INPUT -i wg0 -p tcp --dport 9000 -j ACCEPT
pass "the gateway's own connections to node A get their replies"

# Published ports skip INPUT: the gateway DNATs them to a container, here
# one on the test's network
docker run -d --name $p-app --network $net "$alpine" nc -lk -p 8000 -e echo "app 8000" >/dev/null
app=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" $p-app)
agent $p-gw sh -c "iptables -t nat -A POSTROUTING -d $app -j MASQUERADE
	for port in 443 7000; do iptables -t nat -A PREROUTING -i wg0 -p tcp --dport \$port -j DNAT --to $app:8000; done"
opens $p-ahost 10.88.0.1 443 "app 8000" || fail "node A can't open a served port that's published by a container"
opens $p-ahost 10.88.0.1 7000 app && fail "node A opened a container's published port 7000 over the tunnel"
pass "published ports: 443 is open to node A, 7000 isn't"
agent $p-gw iptables -t nat -F

# 5. Private services: the golden files again. "shop" and "blog" are apps on
# networks of their own, on node A and on the gateway; their interfaces
# there are named as the bridges in the files.
golden() {
	sed -e "s|c2y8w6K2ErrYQ0n5O9a6M8QZ2+Ve4r9oYw7nFQm3mXI=|$docktrine_key|" -e "s|hJ2ZbQx1Jm3GIxv0W5f2b5mtDnN9a0nPpQ1yW3bWtBk=|$gw|" \
		-e "s|Wl0tIt9rG6YQ1k6p4X0b4f8xQ3aPpH8a1y0nE2c9nWY=|$a|" -e "s|q9n4k1mZ8eV6r2tY0uI3oP5aS7dF9gH1jK3lZ5xC7vA=|$b|" \
		-e "s|wg.example.com|$p-gwhost|" "$here/../internal/wgnet/testdata/$1.golden.json"
}
apply() { # apply AGENT < CONFIG
	out=$(agent "$1" docktrine-wg apply) || fail "$1: apply refused: $out"
}
ip_on() { docker inspect -f "{{(index .NetworkSettings.Networks \"$2\").IPAddress}}" "$1"; }
for app in shop blog; do
	docker network create $p-$app >/dev/null
	docker run -d --name $p-$app --network $p-$app --cap-add NET_ADMIN "$alpine" sleep infinity >/dev/null
	for host in $p-ahost $p-gwhost; do
		docker network connect $p-$app $host
		on $host sh -c "dev=\$(ip -o -4 addr | awk '/ $(ip_on $host $p-$app)\\// {print \$2}')
			ip link set \$dev down && ip link set \$dev name br-$app && ip link set br-$app up"
	done
done
# The apps are on node A, or on the gateway itself
apps_on() { for app in shop blog; do on $p-$app ip route replace 10.88.0.0/16 via "$(ip_on "$1" $p-$app)"; done; }
apps_on $p-ahost
agent $p-a iptables -t nat -A POSTROUTING -o wg0 -j MASQUERADE # as Docker does
# The load balancer's ports: db's at 20001 (tcp 5432) and 20003 (tcp 3000), other's at 20004
docker exec -d $p-gwhost nc -lk -p 20001 -e echo "service db"
docker exec -d $p-gwhost nc -lk -p 20003 -e cat
docker exec -d $p-gwhost nc -lk -p 20004 -e echo "service other"
sleep 1
db=10.88.255.254
other=10.88.255.253
gwhost_ip=$(ip_on $p-gwhost $net)
opens $p-bhost "$gwhost_ip" 20001 "service db" && opens $p-gwhost ::1 20001 "service db" ||
	fail "the port behind a service isn't open before the rules (IPv4 and IPv6): the next checks would prove nothing"

golden gateway-services | apply $p-gw
golden node-consumer | apply $p-a
agent $p-a iptables -S FORWARD | grep -q SVC-FWD || fail "node A: no DOCKER-USER, and FORWARD doesn't stand in for it"
services() { # services WHERE
	opens $p-shop $db 5432 "service db" || fail "$1: shop can't open db"
	opens $p-blog $db 5432 service && fail "$1: blog opened db"
	opens $p-shop $other 5432 service && fail "$1: shop opened other"
	opens $p-shop 10.88.0.1 20001 service && fail "$1: shop opened the port behind db"
	opens $p-blog 10.88.0.1 5432 "gateway 5432" || fail "$1: blog can't open a private route"
	pass "$1: shop opens db; blog doesn't, nor shop another service or the port behind; private routes work"
}
services "apps on node A"
agent $p-a sh -c 'iptables -N DOCKER-USER && iptables -A FORWARD -j DOCKER-USER'
golden node-consumer | apply $p-a
agent $p-a iptables -S FORWARD | grep -q SVC-FWD && fail "node A: the jump stayed in FORWARD"
services "node A, with DOCKER-USER"
opens $p-ahost $db 5432 service && fail "node A itself opened db"
opens $p-bhost $db 5432 service && fail "node B, with no consumer, opened db"
opens $p-bhost "$gwhost_ip" 20001 service && fail "the port behind db is open from outside"
opens $p-gwhost ::1 20001 service && fail "the port behind db is open over IPv6"
pass "refused: the nodes themselves, and the port behind db from outside and over IPv6"

# A connection that's open when its link is revoked, on either side
cuts() { # cuts WHERE AGENT GOLDEN JQ-CONDITION: removes the rules that match
	docker exec -d $p-shop sh -c "(while :; do echo x; sleep 0.1; done) | nc $db 3000 >/tmp/held"
	sleep 1.5
	golden "$3" | jq ".firewall[].rules |= map(select(($4) | not))" | apply "$2"
	sleep 0.5
	local n m
	n=$(on $p-shop sh -c 'wc -l </tmp/held')
	sleep 1.5
	m=$(on $p-shop sh -c 'wc -l </tmp/held')
	[ "$n" -gt 5 ] && [ "$n" = "$m" ] || fail "$1: the connection went on after revoking ($n, then $m answers)"
	opens $p-shop $db 5432 service && fail "$1: shop opened db after revoking"
	on $p-shop killall nc
	golden "$3" | apply "$2"
	opens $p-shop $db 5432 "service db" || fail "$1: shop can't open db once it's allowed again"
	pass "$1: revoking cuts an open connection ($n answers, then none) and allowing opens it again"
}
cuts "on the node" $p-a node-consumer 'index("br-shop")'
cuts "on the gateway" $p-gw gateway-services 'index("10.88.0.16/32") and index("ACCEPT")'

apps_on $p-gwhost
services "apps on the gateway"
opens $p-gwhost $db 5432 service && fail "the gateway itself opened db"
cuts "bridge on the gateway" $p-gw gateway-services 'index("br-shop")'

# 6. The network's DNS: the gateway-dns golden file, with two devices that
# run WireGuard by hand (wg-quick needs resolvconf for DNS =). d1 may see
# prod.shop-db.internal and prod.notes.internal, d2 notes alone.
dev_up() { # dev_up NAME ADDRESS: prints its public key
	docker run -d --name "$1" --network $net --cap-add NET_ADMIN --entrypoint sleep "$image" infinity >/dev/null
	on "$1" apk add -q --no-cache bind-tools >/dev/null 2>&1 || fail "$1: apk add bind-tools"
	on "$1" sh -c "wg genkey >/tmp/key && ip link add wg0 type wireguard &&
		wg set wg0 private-key /tmp/key peer $gw endpoint $p-gwhost:51820 allowed-ips 10.88.0.0/16 persistent-keepalive 5 &&
		ip addr add $2/32 dev wg0 && ip link set wg0 up && ip route add 10.88.0.0/16 dev wg0 && wg pubkey </tmp/key"
}
d1=$(dev_up $p-d1 10.88.255.200)
d2=$(dev_up $p-d2 10.88.255.201)
dns_config() { golden gateway-dns | sed -e "s|BBECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=|$d1|" -e "s|CCECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=|$d2|"; }
# dig QUESTION...: on a device or host, from the network's DNS
ask() { local who=$1; shift; on "$who" dig +time=3 +tries=1 @10.88.0.1 "$@" 2>&1; }
answer() { ask "$@" | awk '/^;; ANSWER SECTION/{f=1;next} f&&NF{print $NF;exit}'; }
status() { ask "$@" | sed -n 's/.*status: \([A-Z]*\),.*/\1/p'; }

# Port 53 taken on the gateway's address before the DNS starts: busybox nc
# listening on tcp, which no SO_REUSEADDR can share
on -d $p-gwhost sh -c 'echo $$ >/tmp/taken.pid; exec nc -l -s 10.88.0.1 -p 53'
sleep 1
dns_config | apply $p-gw
sleep 2
taken=$(agent $p-gw docktrine-wg status | jq -r '.dns.error // ""')
grep -q "something else on the gateway listens on port 53" <<<"$taken" ||
	fail "port 53 taken: $(agent $p-gw docktrine-wg status | jq -c .dns)"
pass "port 53 taken: status says \"$taken\""
on $p-gwhost sh -c 'kill $(cat /tmp/taken.pid)'
for n in $(seq 1 20); do
	[ "$(agent $p-gw docktrine-wg status | jq -r '.dns.listening')" = 10.88.0.1 ] && break
	[ "$n" = 20 ] && fail "the DNS didn't start once port 53 was free: $(agent $p-gw docktrine-wg status | jq -c .dns)"
	sleep 0.5
done
pass "port 53 freed: the DNS listens on 10.88.0.1 within $((n / 2 + 1)) s"

for n in $(seq 1 30); do
	# Devices can't ping the gateway: only port 53 is theirs
	[ "$(answer $p-d1 prod.notes.internal)" = 10.88.255.252 ] && break
	[ "$n" = 30 ] && fail "d1 gets no answer from the network's DNS: $(ask $p-d1 prod.notes.internal)"
done
[ "$(answer $p-d1 prod.shop-db.internal)" = 10.88.255.254 ] || fail "d1: prod.shop-db.internal: $(ask $p-d1 prod.shop-db.internal)"
[ "$(answer $p-d1 +tcp PROD.Shop-DB.internal)" = 10.88.255.254 ] || fail "d1 over tcp: $(ask $p-d1 +tcp prod.shop-db.internal)"
[ "$(answer $p-d2 prod.notes.internal)" = 10.88.255.252 ] || fail "d2: prod.notes.internal: $(ask $p-d2 prod.notes.internal)"
pass "devices get the names they may see, over udp and tcp, in any case"
[ "$(status $p-d2 prod.shop-db.internal)" = NXDOMAIN ] || fail "d2 got shop-db's name: $(ask $p-d2 prod.shop-db.internal)"
[ "$(status $p-d1 prod.ghost.internal)" = NXDOMAIN ] || fail "d1 got a name nobody may see: $(ask $p-d1 prod.ghost.internal)"
[ "$(status $p-d1 AAAA prod.notes.internal)" = NOERROR ] && [ -z "$(answer $p-d1 AAAA prod.notes.internal)" ] || fail "AAAA: $(ask $p-d1 AAAA prod.notes.internal)"
pass "a name the device may not see doesn't exist (NXDOMAIN), nor one nobody may; AAAA is empty"
# The gateway's resolver: dnsmasq on a machine outside the tunnel (Docker's
# own DNS on the gateway's host went with the nat table above)
docker run -d --name $p-out --network $net --cap-add NET_ADMIN --entrypoint sleep "$image" infinity >/dev/null
on $p-out apk add -q --no-cache bind-tools dnsmasq >/dev/null 2>&1 || fail "apk add bind-tools dnsmasq"
on -d $p-out dnsmasq -k --no-resolv --no-hosts --address=/upstream.test/192.0.2.7
out_ip=$(ip_on $p-out $net)
# Written on the host, whose file the agent has too: its own is read-only
on $p-gwhost cp /etc/resolv.conf /tmp/resolv.conf.smoke
on $p-gwhost sh -c "echo 'nameserver $out_ip' >/etc/resolv.conf"
[ "$(answer $p-d1 upstream.test)" = 192.0.2.7 ] || fail "d1: upstream.test wasn't passed on: $(ask $p-d1 upstream.test)"
[ "$(answer $p-d1 +tcp upstream.test)" = 192.0.2.7 ] || fail "d1: upstream.test wasn't passed on over tcp: $(ask $p-d1 +tcp upstream.test)"
pass "other names go to the gateway's resolver, over udp and tcp"

# Refused: node A over the tunnel, and a machine outside it routed to the
# gateway's address
# (busybox's nslookup and nc on node A, whose host can't install dig)
got=$(on $p-a nslookup -timeout=3 prod.notes.internal 10.88.0.1 2>&1 || true)
grep -q 'timed out' <<<"$got" || fail "node A got an answer: $got"
on $p-a nc -w 3 10.88.0.1 53 </dev/null 2>/dev/null && fail "node A opened tcp/53 on the gateway"
on $p-out ip route add 10.88.0.0/16 via "$gwhost_ip"
on $p-out ping -c1 -W2 10.88.0.1 >/dev/null || fail "outside: 10.88.0.1 isn't reachable, the next check would prove nothing"
ask $p-out prod.notes.internal | grep -q 'status:' && fail "a machine outside the tunnel got an answer"
ask $p-out +tcp prod.notes.internal | grep -q 'status:' && fail "a machine outside the tunnel got an answer over tcp"
pass "no answer to node A or to a machine outside the tunnel, over udp or tcp"

# A dead upstream, whose packets go nowhere: SERVFAIL after the agent's
# timeout, and .internal names answered at once meanwhile
# (routed to the outside machine, which doesn't forward: no error comes back)
on $p-gwhost sh -c "echo 'nameserver 192.0.2.1' >/etc/resolv.conf"
agent $p-gw ip route add 192.0.2.1/32 via "$out_ip"
on -d $p-d1 sh -c "dig +time=5 +tries=1 @10.88.0.1 upstream.test >/tmp/dead"
start=$(date +%s%N)
sleep 0.3
[ "$(answer $p-d1 prod.notes.internal)" = 10.88.255.252 ] || fail "with a dead upstream: $(ask $p-d1 prod.notes.internal)"
internal_ms=$((($(date +%s%N) - start) / 1000000 - 300))
sleep 3
got=$(on $p-d1 cat /tmp/dead)
grep -q 'status: SERVFAIL' <<<"$got" || fail "dead upstream: $got"
ms=$(sed -n 's/;; Query time: \([0-9]*\) msec/\1/p' <<<"$got")
agent $p-gw ip route del 192.0.2.1/32
pass "dead upstream: SERVFAIL after $ms ms; meanwhile a .internal name in $internal_ms ms"
on $p-gwhost sh -c "echo 'nameserver $out_ip' >/etc/resolv.conf"
[ "$(answer $p-d1 upstream.test)" = 192.0.2.7 ] || fail "upstream back: $(ask $p-d1 upstream.test)"
on $p-gwhost sh -c 'cat /tmp/resolv.conf.smoke >/etc/resolv.conf'
pass "the upstream back: answered again at once"

# Access changes: d1 loses shop-db, and the DNS follows within a second or two
dns_config | jq '.dns.names |= map(.devices -= ["10.88.255.200"] | select(.devices != []))' | apply $p-gw
for n in $(seq 1 10); do
	[ "$(status $p-d1 prod.shop-db.internal)" = NXDOMAIN ] && break
	[ "$n" = 10 ] && fail "d1 still gets shop-db's name"
	sleep 0.5
done
pass "a name taken away is gone within $((n / 2 + 1)) s"
# Without devices the DNS stops
golden gateway-services | apply $p-gw
sleep 2
ask $p-d1 prod.notes.internal | grep -q 'status:' && fail "the DNS still answers without devices"
agent $p-gw docktrine-wg status | jq -e '.dns == null' >/dev/null || fail "status still has dns"
pass "a config without devices: no DNS"
docker rm -f $p-d1 $p-d2 $p-out >/dev/null

# 7. The interface outlives the container; a new one carries on
docker rm -f $p-gw >/dev/null
on $p-gwhost ip link show wg0 >/dev/null || fail "wg0 went with the gateway's container"
on $p-ahost ping -c1 -W2 10.88.0.1 >/dev/null || fail "tunnel down without the gateway's container"
pass "gateway's container removed: wg0 stays, node A still reaches it"
start_agent $p-gw $p-gwhost
sleep 3
[ "$(pubkey $p-gw)" = "$gw" ] || fail "a new container made a new key"
docker logs $p-gw 2>&1 | grep -q 'applied:' && fail "a new container changed what was in place: $(docker logs $p-gw 2>&1)"
pass "a new container on the same volume: same key, nothing to change"

# 8. Drift: a peer removed by hand comes back
agent $p-gw wg set wg0 peer "$a" remove
for n in $(seq 1 10); do
	agent $p-gw wg show wg0 peers | grep -qx "$a" && break
	[ "$n" = 10 ] && fail "the daemon didn't put node A's peer back"
	sleep 1
done
pass "a peer removed by hand is put back by the daemon"

# 9. Down
out=$(agent $p-a docktrine-wg down) || fail "down: $out"
on $p-ahost ip link show wg0 >/dev/null 2>&1 && fail "down left wg0"
agent $p-a iptables -S | grep -q DOCKTRINE-WG && fail "down left chains: $(agent $p-a iptables -S)"
out=$(agent $p-gw docktrine-wg down) || fail "gateway: down: $out"
agent $p-gw sh -c 'iptables -S; iptables -t nat -S; ip6tables -S' | grep DOCKTRINE && fail "gateway: down left chains"
agent $p-a test ! -e /var/lib/docktrine-wg/config.json || fail "down left the config"
agent $p-a test -e /var/lib/docktrine-wg/private.key || fail "down removed the key"
pass "down removes wg0, the chains and the config, and keeps the key"
out=$(agent $p-a docktrine-wg down forget) || fail "down forget: $out"
agent $p-a test ! -e /var/lib/docktrine-wg/private.key || fail "down forget kept the key"
[ "$(pubkey $p-a)" != "$a" ] || fail "the same key came back after down forget"
pass "down forget removes the key too: the next one is new"

echo "PASS"
