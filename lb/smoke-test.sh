#!/usr/bin/env bash
# Smoke test for the docktrine-lb image. Needs Docker; touches nothing but
# the containers, volumes and network it creates (all named lb-smoke-*).
#
#   lb/smoke-test.sh                 # builds docktrine-lb:smoke first
#   lb/smoke-test.sh IMAGE           # tests an image that already exists
#
# It checks that:
#   - the binary has caddy-l4 and the Cloudflare DNS provider
#   - the admin API answers on the Unix socket and never on TCP, even after
#     a config with no admin block is loaded
#   - it runs with the limits Docktrine gives it: one capability, a read-only
#     filesystem and no new privileges, all read from inside
#   - HTTP, HTTPS, HTTP/3 and layer-4 (TCP and UDP) routes are loaded and
#     served, on ports 80 and 443
#   - the firewall blocks an attack and lets an upload through, and the
#     attack's event says so
#   - a rate limit refuses with 429, and its counters survive a reload
#   - refusals ban a public address, not a private one; a ban lifts, and is
#     enforced again once it's given back after a restart
#   - after a restart, and in a new container, the config is resumed, the
#     certificate kept and every route still serves
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
image="${1:-}"
# Pinned helper images: a backend and a client for the admin socket.
busybox=busybox:1.37
curl_image=curlimages/curl:8.11.1

p=lb-smoke
net=$p-net
sock_vol=$p-sock
data_vol=$p-data

# How Docktrine runs it (hostConfig in internal/lb/gateway/swap.go). Docker
# lets anyone bind low ports in a network of its own, but not in the host's,
# where the gateway runs: the sysctl makes it the same here.
limits=(--read-only --cap-drop ALL --cap-add NET_BIND_SERVICE
	--security-opt no-new-privileges -v /tmp
	--sysctl net.ipv4.ip_unprivileged_port_start=1024)

cleanup() {
	docker rm -fv $p-lb $p-backend $p-udp $p-h3 >/dev/null 2>&1 || true
	docker volume rm $sock_vol $data_vol >/dev/null 2>&1 || true
	docker network rm $net >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; docker logs --tail 30 $p-lb >&2 2>&1 || true; exit 1; }
pass() { echo "ok   $*"; }

if [ -z "$image" ]; then
	image=docktrine-lb:smoke
	docker build -q -t "$image" "$here" >/dev/null
fi
echo "image: $image"

cleanup
docker network create $net >/dev/null
docker volume create $sock_vol >/dev/null
docker volume create $data_vol >/dev/null

# Admin API over the socket, from another container sharing the volume,
# as the docktrine container will, and as root like it: the socket is 0600.
admin() {
	docker run --rm --network none --user 0 -v $sock_vol:/run/docktrine-lb "$curl_image" \
		-sS --fail-with-body --unix-socket /run/docktrine-lb/admin.sock "$@"
}
# A request from a container on the test network.
client() {
	docker run --rm --network $net "$curl_image" -sS --max-time 5 "$@"
}

start_lb() {
	docker run -d --name $p-lb --network $net "${limits[@]}" \
		-v $data_vol:/data -v $sock_vol:/run/docktrine-lb "$image" >/dev/null
}

wait_socket() {
	for _ in $(seq 1 50); do
		admin http://lb/config/ >/dev/null 2>&1 && return 0
		sleep 0.2
	done
	fail "admin API did not come up on the socket"
}

# Fails if anything in the lb container listens on TCP 2019 (0x07E3), on
# IPv4 or IPv6.
no_tcp_admin() {
	if docker exec $p-lb sh -c 'cat /proc/net/tcp /proc/net/tcp6' | awk '$4 == "0A" {print $2}' | grep -qi ':07E3$'; then
		fail "admin API is listening on TCP 2019 ($1)"
	fi
	docker exec $p-lb wget -q -T 2 -O /dev/null http://127.0.0.1:2019/config/ 2>/dev/null &&
		fail "admin API answered on 127.0.0.1:2019 ($1)"
	pass "admin API not on TCP ($1)"
}

# 1. Modules
mods=$(docker run --rm --entrypoint caddy "$image" list-modules)
grep -qx 'layer4' <<<"$mods" || fail "layer4 module missing"
grep -qx 'layer4.handlers.proxy' <<<"$mods" || fail "layer4.handlers.proxy missing"
grep -qx 'dns.providers.cloudflare' <<<"$mods" || fail "dns.providers.cloudflare missing"
grep -qx 'http.reverse_proxy.upstreams.docktrine' <<<"$mods" || fail "http.reverse_proxy.upstreams.docktrine missing"
grep -qx 'http.handlers.docktrine_traffic' <<<"$mods" || fail "http.handlers.docktrine_traffic missing"
grep -qx 'http.handlers.docktrine_limit' <<<"$mods" || fail "http.handlers.docktrine_limit missing"
grep -qx 'http.handlers.docktrine_ban' <<<"$mods" || fail "http.handlers.docktrine_ban missing"
grep -qx 'admin.api.docktrine' <<<"$mods" || fail "admin.api.docktrine missing"
for m in http.reverse_proxy layer4.proxy; do
	grep -qx "$m.selection_policies.docktrine_tiers" <<<"$mods" || fail "$m.selection_policies.docktrine_tiers missing"
done
grep -qx 'layer4.proxy.selection_policies.docktrine_random_choose' <<<"$mods" || fail "layer4.proxy.selection_policies.docktrine_random_choose missing"
pass "modules: layer4, layer4.handlers.proxy, dns.providers.cloudflare, docktrine upstreams, traffic, limit, ban, admin, tiers and random_choose"
echo "     $(docker run --rm --entrypoint caddy "$image" version)"

# 2. Backend: a static page on :80
docker run -d --name $p-backend --network $net --network-alias backend "$busybox" \
	sh -c 'mkdir -p /www && echo hello-from-backend > /www/index.html && exec httpd -f -p 80 -h /www' >/dev/null

docker run -d --name $p-udp --network $net --network-alias udp "$busybox" \
	udpsvd -E 0.0.0.0 7000 cat >/dev/null
# curl here has no HTTP/3: a second Caddy asks for it, and nothing else
h3='{"apps": {"http": {"servers": {"h3": {"listen": [":8081"], "automatic_https": {"disable": true},
  "routes": [{"handle": [{"handler": "reverse_proxy", "upstreams": [{"dial": "'$p-lb':443"}],
    "headers": {"request": {"set": {"Host": ["smoke.test"]}}},
    "transport": {"protocol": "http", "versions": ["3"], "tls": {"server_name": "smoke.test", "insecure_skip_verify": true}}}]}]}}}}}'
docker run -d --name $p-h3 --network $net -e "CONFIG=$h3" --entrypoint sh "$image" \
	-c 'printf %s "$CONFIG" >/tmp/h3.json && exec caddy run --config /tmp/h3.json' >/dev/null

# 3. First start: empty config, admin on the socket only
start_lb
wait_socket
[ "$(admin http://lb/config/)" = "null" ] || fail "first start should have an empty config"
pass "first start: empty config, admin API on the socket"
no_tcp_admin "empty config"

# Its limits, from inside: 0x400 is NET_BIND_SERVICE
check_limits() {
	local status set
	status=$(docker exec $p-lb cat /proc/1/status)
	for set in CapInh CapPrm CapEff CapBnd CapAmb; do
		case "$set $(awk -v s=$set: '$1 == s {print $2}' <<<"$status")" in
			CapInh\ 0000000000000000 | CapAmb\ 0000000000000000) ;;
			CapPrm\ 0000000000000400 | CapEff\ 0000000000000400 | CapBnd\ 0000000000000400) ;;
			*) fail "capabilities: $(grep Cap <<<"$status" | tr '\n\t' '  ')" ;;
		esac
	done
	grep -q '^NoNewPrivs:[[:space:]]*1$' <<<"$status" || fail "may gain new privileges"
	for f in /etc/x /usr/bin/x /run/x /x; do
		docker exec $p-lb touch $f 2>/dev/null && fail "wrote $f"
	done
	docker exec $p-lb touch /tmp/x || fail "can't write /tmp"
	pass "one capability, no new privileges, read-only but for its volumes ($1)"
}
check_limits "first start"

# 4. Load an HTTP route and a layer-4 route. The config deliberately has no
# admin block: CADDY_ADMIN must keep the API on the socket.
config='{
  "apps": {
    "http": {
      "servers": {
        "smoke": {
          "listen": [":80"],
          "automatic_https": {"disable": true},
          "trusted_proxies": {"source": "static", "ranges": ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]},
          "client_ip_headers": ["X-Forwarded-For"],
          "routes": [{
            "match": [{"host": ["smoke.test"]}],
            "handle": [
              {"handler": "docktrine_ban", "route": "1"},
              {"handler": "docktrine_limit", "route": "1", "limits": [{"path": "/login", "requests": 2, "per": "1h", "mode": "block"}]},
              {"handler": "reverse_proxy", "upstreams": [{"dial": "backend:80"}]}
            ],
            "terminal": true
          }, {
            "match": [{"host": ["firewall.test"]}],
            "handle": [
              {"handler": "docktrine_waf", "route": "2", "mode": "block"},
              {"handler": "static_response", "status_code": 200, "body": "passed"}
            ],
            "terminal": true
          }]
        },
        "smoke-tls": {
          "listen": [":443"],
          "automatic_https": {"disable": true},
          "tls_connection_policies": [{}],
          "routes": [{
            "match": [{"host": ["smoke.test"]}],
            "handle": [
              {"handler": "headers", "response": {"set": {"X-Proto": ["{http.request.proto}"]}}},
              {"handler": "reverse_proxy", "upstreams": [{"dial": "backend:80"}]}
            ]
          }]
        }
      }
    },
    "tls": {
      "certificates": {"automate": ["smoke.test"]},
      "automation": {"policies": [{"subjects": ["smoke.test"], "issuers": [{"module": "internal"}]}]}
    },
    "pki": {"certificate_authorities": {"local": {"install_trust": false}}},
    "layer4": {
      "servers": {
        "smoke-tcp": {
          "listen": [":9000"],
          "routes": [{
            "handle": [{"handler": "proxy", "upstreams": [{"dial": ["backend:80"]}]}]
          }]
        },
        "smoke-udp": {
          "listen": ["udp/:9001"],
          "routes": [{
            "handle": [{"handler": "proxy", "upstreams": [{"dial": ["udp/udp:7000"]}]}]
          }]
        }
      }
    }
  }
}'
admin -X POST -H 'Content-Type: application/json' -d "$config" http://lb/load >/dev/null ||
	fail "config refused"
pass "config with HTTP, HTTPS, firewall and layer-4 routes loaded"
no_tcp_admin "config without an admin block"

check_routes() {
	out=$(client -H 'Host: smoke.test' http://$p-lb:80/) || fail "HTTP route ($1): request failed"
	[ "$out" = hello-from-backend ] || fail "HTTP route ($1): got '$out'"
	# Caddy answers a host no route matches with an empty 200; what matters
	# here is that the backend isn't reached.
	out=$(client -H 'Host: other.test' http://$p-lb:80/ || true)
	[ "$out" != hello-from-backend ] || fail "HTTP route ($1): unmatched host reached the backend"
	pass "HTTP route served, unmatched host not ($1)"
	out=$(client http://$p-lb:9000/) || fail "layer-4 route ($1): request failed"
	[ "$out" = hello-from-backend ] || fail "layer-4 route ($1): got '$out'"
	pass "layer-4 route served ($1)"
	# HTTPS and HTTP/3, on 443. The certificate takes a moment the first time
	local crt
	for _ in $(seq 1 25); do
		out=$(client -k --connect-to smoke.test:443:$p-lb:443 https://smoke.test/ 2>&1) && break
		sleep 0.2
	done
	[ "$out" = hello-from-backend ] || fail "HTTPS route ($1): got '$out'"
	crt=$(docker exec $p-lb sha256sum /data/caddy/certificates/local/smoke.test/smoke.test.crt)
	[ "$crt" = "${certificate:=$crt}" ] || fail "the certificate changed ($1)"
	out=$(client -i --retry 5 --retry-connrefused --retry-delay 1 http://$p-h3:8081/ | tr -d '\r') || fail "HTTP/3 ($1): request failed"
	[[ "$out" == *hello-from-backend* ]] && grep -qix 'x-proto: HTTP/3.0' <<<"$out" || fail "HTTP/3 ($1): got '$out'"
	pass "HTTPS and HTTP/3 served, same certificate ($1)"
	out=$(docker run --rm --network $net "$busybox" sh -c "(echo ping; sleep 1) | timeout 1 nc -u $p-lb 9001" 2>/dev/null || true)
	[ "$out" = ping ] || fail "UDP route ($1): got '$out'"
	pass "UDP route served ($1)"
	# The firewall reads an upload from a file of its own under /tmp
	out=$(docker run --rm --network $net "$curl_image" -s -o /dev/null -w '%{http_code} ' --max-time 10 -H 'Host: firewall.test' \
		-F 'file=@/etc/hosts;filename=hosts.txt' http://$p-lb:80/ \
		--next -s -o /dev/null -w '%{http_code} ' -H 'Host: firewall.test' "http://$p-lb:80/?id=1%27%20OR%20%271%27=%271%27%20UNION%20SELECT%20password%20FROM%20users--")
	[ "$out" = "200 403 " ] || fail "firewall ($1): an upload and an attack got '$out'"
	out=$(admin http://lb/docktrine/waf/events)
	[[ "$out" =~ \"status\":0,\"client_ok\":[1-9][0-9]*,\"credentials\":false ]] || fail "firewall ($1): no evidence in $out"
	pass "firewall lets an upload through and blocks an attack ($1)"
}

# Checks: what a route's firewall would answer, without a route or an event
check_requests() {
	local attack='"method":"GET","target":"/search?id=1%27%20OR%20%271%27=%271%27%20UNION%20SELECT%20password%20FROM%20users--"' last out
	last=$(admin http://lb/docktrine/waf/events | grep -o '"last":[0-9]*')
	out=$(admin -X POST -H 'Content-Type: application/json' http://lb/docktrine/waf/check -d '{"firewall":{'"$1"'},"requests":[
		{"name":"home","method":"GET","target":"/"},{"name":"attack",'"$attack"'},
		{"name":"upload","method":"POST","target":"/up","headers":{"Content-Type":"application/octet-stream"},"body_base64":"AP/+"}]}')
	out=$(grep -oE '"status":[0-9]+,"passed":(true|false)|"stopped"' <<<"$out" | grep -oE '[0-9]+|stopped' | tr '\n' ' ')
	[ "$out" = "$2" ] || fail "check with {$1}: got '$out'"
	[ "$(admin http://lb/docktrine/waf/events | grep -o '"last":[0-9]*')" = "$last" ] || fail "a check's events were kept"
}
check_routes "after load"
check_requests '' "200 403 200 "
check_requests '"exclusions":[{"rule":930000,"to":942999,"path":"/search"}]' "200 200 200 "
[[ "$(admin http://lb/docktrine/state)" == *'"waf_checks":true'* ]] || fail "the state doesn't say it checks requests"
pass "checks judge requests by the settings given, and keep no event"

# The rate limit: two requests to /login, then 429, also after the config is
# loaded again; other paths go on
login() {
	docker run --rm --network $net "$curl_image" -s -o /dev/null -w '%{http_code} ' --max-time 5 \
		-H 'Host: smoke.test' "http://$p-lb:80/login?[1-$1]"
}
codes=$(login 4)
[ "$codes" = "404 404 429 429 " ] || fail "rate limit: got '$codes'"
admin -X POST -H 'Content-Type: application/json' -H 'Cache-Control: must-revalidate' -d "$config" http://lb/load >/dev/null
codes=$(login 1)
[ "$codes" = "429 " ] || fail "rate limit after a reload: got '$codes'"
pass "rate limit refuses past 2 requests, and a reload doesn't reset it"
check_routes "after the limit"

# Bans: 3 refused requests (on top of the 2 let through) ban a visitor on
# every path. X-Forwarded-For says who it is, as behind a trusted proxy.
from() {
	docker run --rm --network $net "$curl_image" -s -o /dev/null -w '%{http_code} ' --max-time 5 \
		-H 'Host: smoke.test' -H "X-Forwarded-For: $1" "http://$p-lb:80$2"
}
admin -X PUT -H 'Content-Type: application/json' http://lb/docktrine/bans -d \
	'{"policy": {"hash": "smoke", "enabled": true, "hits": 3, "window": "10m", "first": "10m", "longest": "24h", "never": ["203.0.113.8/32"]}}'
codes=$(from 203.0.113.7 '/login?[1-6]')$(from 203.0.113.7 /)
[ "$codes" = "404 404 429 429 429 403 403 " ] || fail "ban: got '$codes'"
for ip in 203.0.113.8 10.1.2.3; do
	codes=$(from $ip '/login?[1-8]')$(from $ip /)
	[ "$codes" = "404 404 429 429 429 429 429 429 200 " ] || fail "$ip must never be banned: got '$codes'"
done
bans=$(admin http://lb/docktrine/bans)
[[ "$bans" == *'"address":"203.0.113.7"'* && "$bans" != *203.0.113.8* && "$bans" != *10.1.2.3* ]] || fail "bans listed: $bans"
admin -X DELETE 'http://lb/docktrine/bans?address=203.0.113.7'
[ "$(from 203.0.113.7 /)" = "200 " ] || fail "still refused after the ban was lifted"
pass "refusals ban a public address everywhere, not a private or an allowed one, and lifting lets it in"

# 5. Restart: the config comes back from the autosave in /data
docker restart $p-lb >/dev/null
wait_socket
[ "$(admin http://lb/config/apps/http/servers/smoke/listen/0)" = '":80"' ] ||
	fail "config not resumed after restart"
pass "config resumed after restart"
no_tcp_admin "after restart"
check_routes "after restart"
# The bans went with the process; Docktrine gives them back
[ "$(from 203.0.113.7 /)" = "200 " ] || fail "nobody should be banned before the bans are given back"
printf '%s' "$bans" | sed 's/^{.*"bans":\(\[.*\]\),"more":false}$/{"policy":{"hash":"smoke","enabled":true,"hits":3,"window":"10m","first":"10m","longest":"24h","never":[]},"bans":\1}/' |
	docker run -i --rm --network none --user 0 -v $sock_vol:/run/docktrine-lb "$curl_image" \
		-sS --fail-with-body --unix-socket /run/docktrine-lb/admin.sock -X PUT -H 'Content-Type: application/json' --data-binary @- http://lb/docktrine/bans
[ "$(from 203.0.113.7 /)$(from 203.0.113.9 /)" = "403 200 " ] || fail "a ban given back isn't enforced"
pass "a ban given back after a restart is enforced"

# 6. A new container on the same volumes (an upgrade is a container swap)
docker rm -fv $p-lb >/dev/null
start_lb
wait_socket
check_limits "new container"
# Its connection to the old container is gone
docker restart -t 0 $p-h3 >/dev/null
check_routes "new container, same /data"

echo "PASS"
