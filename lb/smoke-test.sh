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
#   - an HTTP route and a layer-4 (TCP) route are loaded and served
#   - a rate limit refuses with 429, and its counters survive a reload
#   - refusals ban a public address, not a private one; a ban lifts, and is
#     enforced again once it's given back after a restart
#   - after a restart the config is resumed and both routes still serve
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

cleanup() {
	docker rm -f $p-lb $p-backend >/dev/null 2>&1 || true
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
	docker run -d --name $p-lb --network $net \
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

# 3. First start: empty config, admin on the socket only
start_lb
wait_socket
[ "$(admin http://lb/config/)" = "null" ] || fail "first start should have an empty config"
pass "first start: empty config, admin API on the socket"
no_tcp_admin "empty config"

# 4. Load an HTTP route and a layer-4 route. The config deliberately has no
# admin block: CADDY_ADMIN must keep the API on the socket.
config='{
  "apps": {
    "http": {
      "servers": {
        "smoke": {
          "listen": [":8080"],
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
          }]
        }
      }
    },
    "layer4": {
      "servers": {
        "smoke-tcp": {
          "listen": [":9000"],
          "routes": [{
            "handle": [{"handler": "proxy", "upstreams": [{"dial": ["backend:80"]}]}]
          }]
        }
      }
    }
  }
}'
admin -X POST -H 'Content-Type: application/json' -d "$config" http://lb/load >/dev/null ||
	fail "config refused"
pass "config with an HTTP and a layer-4 route loaded"
no_tcp_admin "config without an admin block"

check_routes() {
	out=$(client -H 'Host: smoke.test' http://$p-lb:8080/) || fail "HTTP route ($1): request failed"
	[ "$out" = hello-from-backend ] || fail "HTTP route ($1): got '$out'"
	# Caddy answers a host no route matches with an empty 200; what matters
	# here is that the backend isn't reached.
	out=$(client -H 'Host: other.test' http://$p-lb:8080/ || true)
	[ "$out" != hello-from-backend ] || fail "HTTP route ($1): unmatched host reached the backend"
	pass "HTTP route served, unmatched host not ($1)"
	out=$(client http://$p-lb:9000/) || fail "layer-4 route ($1): request failed"
	[ "$out" = hello-from-backend ] || fail "layer-4 route ($1): got '$out'"
	pass "layer-4 route served ($1)"
}
check_routes "after load"

# The rate limit: two requests to /login, then 429, also after the config is
# loaded again; other paths go on
login() {
	docker run --rm --network $net "$curl_image" -s -o /dev/null -w '%{http_code} ' --max-time 5 \
		-H 'Host: smoke.test' "http://$p-lb:8080/login?[1-$1]"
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
		-H 'Host: smoke.test' -H "X-Forwarded-For: $1" "http://$p-lb:8080$2"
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
[ "$(admin http://lb/config/apps/http/servers/smoke/listen/0)" = '":8080"' ] ||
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
docker rm -f $p-lb >/dev/null
start_lb
wait_socket
check_routes "new container, same /data"

echo "PASS"
