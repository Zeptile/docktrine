#!/usr/bin/env bash
# Smoke test for the docktrine-wg image. Needs Docker and the host's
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
	docker rm -f $p-app $p-gw $p-gwhost $p-a $p-ahost $p-b $p-bhost >/dev/null 2>&1 || true
	docker volume rm $p-gw $p-a $p-b >/dev/null 2>&1 || true
	docker network rm $net >/dev/null 2>&1 || true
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
		--sysctl net.ipv4.ip_forward="$2" "$alpine" sleep infinity >/dev/null
}
# The agent, in its host's namespace, as Docktrine runs it
start_agent() {
	local name=$1 host=$2
	shift 2
	docker run -d --name "$name" --network container:"$host" --cap-add NET_ADMIN \
		-e DOCKTRINE_WG_INTERVAL=2s -v "$name":/var/lib/docktrine-wg "$@" "$image" >/dev/null
}
# Runs a command in a host's namespace (as root on that host would)
on() { docker exec "$@"; }
agent() { docker exec -i "$@"; }
pubkey() { agent "$1" docktrine-wg status | sed -n 's/.*"public_key": "\(.*\)".*/\1/p' | head -1; }

start_host $p-gwhost 1
start_host $p-ahost 0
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

# 5. The interface outlives the container; a new one carries on
docker rm -f $p-gw >/dev/null
on $p-gwhost ip link show wg0 >/dev/null || fail "wg0 went with the gateway's container"
on $p-ahost ping -c1 -W2 10.88.0.1 >/dev/null || fail "tunnel down without the gateway's container"
pass "gateway's container removed: wg0 stays, node A still reaches it"
start_agent $p-gw $p-gwhost
sleep 3
[ "$(pubkey $p-gw)" = "$gw" ] || fail "a new container made a new key"
docker logs $p-gw 2>&1 | grep -q 'applied:' && fail "a new container changed what was in place: $(docker logs $p-gw 2>&1)"
pass "a new container on the same volume: same key, nothing to change"

# 6. Drift: a peer removed by hand comes back
agent $p-gw wg set wg0 peer "$a" remove
for n in $(seq 1 10); do
	agent $p-gw wg show wg0 peers | grep -qx "$a" && break
	[ "$n" = 10 ] && fail "the daemon didn't put node A's peer back"
	sleep 1
done
pass "a peer removed by hand is put back by the daemon"

# 7. Down
out=$(agent $p-a docktrine-wg down) || fail "down: $out"
on $p-ahost ip link show wg0 >/dev/null 2>&1 && fail "down left wg0"
agent $p-a iptables -S | grep -q DOCKTRINE-WG && fail "down left chains: $(agent $p-a iptables -S)"
agent $p-a test ! -e /var/lib/docktrine-wg/config.json || fail "down left the config"
agent $p-a test -e /var/lib/docktrine-wg/private.key || fail "down removed the key"
pass "down removes wg0, the chains and the config, and keeps the key"
out=$(agent $p-a docktrine-wg down forget) || fail "down forget: $out"
agent $p-a test ! -e /var/lib/docktrine-wg/private.key || fail "down forget kept the key"
[ "$(pubkey $p-a)" != "$a" ] || fail "the same key came back after down forget"
pass "down forget removes the key too: the next one is new"

echo "PASS"
