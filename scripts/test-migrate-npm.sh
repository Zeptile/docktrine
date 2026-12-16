#!/usr/bin/env bash
# Tests install.sh --migrate-npm for real: a gateway with Nginx Proxy Manager
# and Docktrine v0.2.9, an app on a node, and hosts that aren't Docktrine's,
# all in throwaway containers on this machine. Certificates come from Pebble.
#
#   scripts/test-migrate-npm.sh                 every scenario
#   scripts/test-migrate-npm.sh full check ...  only these
#   scripts/test-migrate-npm.sh list            their names
#   scripts/test-migrate-npm.sh clean           remove everything
#
# KEEP=1 leaves the last gateway running. The first run builds the images and
# a gateway to start from, kept in volumes for the next ones; REBUILD=1 makes
# the images of this tree again, and `clean` drops the rest.
#
# Needs Docker, and a git checkout with the tag v0.2.9. Nothing listens on
# this machine: the gateway has its own network.
set -euo pipefail
cd "$(dirname "$0")/.."

# Never a real server, whatever the caller's shell points at
unset DOCKTRINE_API_URL DOCKTRINE_API_KEY DOCKTRINE_NPM_PASSWORD

p=dt-mig
net=$p-net
gw=$p-gw node=$p-node visitor=$p-visitor
# In 172.16.0.0/12 like Docker's own networks: a firewall here may only let
# those ask its DNS
subnet=172.30.213.0/24 gw_ip=172.30.213.10 node_ip=172.30.213.11 pebble_ip=172.30.213.12 dns_ip=172.30.213.13
old=v0.2.9 new=v9.9.9
repo=ghcr.io/zeptile/docktrine
npm_image=jc21/nginx-proxy-manager:2.12.6
whoami=traefik/whoami:v1.10.3
ingress=traefik:v3.6
pebble=ghcr.io/letsencrypt/pebble:2.8.0
challtestsrv=ghcr.io/letsencrypt/pebble-challtestsrv:2.8.0
tools=$p-tools
work=$PWD/dist/migrate-npm-test
npm_password='lab-"secret"$pass'
hosts="docktrine app wiki photos plainhttp conf loc login tls own name old gone"

say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
fail() { printf '\033[31mFAIL\033[0m %s\n' "$*" >&2; exit 1; }
gwx() { docker exec -i $gw "$@"; }

clean() {
	docker rm -fv $gw $node $visitor $p-pebble $p-dns >/dev/null 2>&1 || true
	docker volume rm $p-docker $p-opt $p-base-docker $p-base-opt $p-node-docker >/dev/null 2>&1 || true
	docker network rm $net >/dev/null 2>&1 || true
	rm -rf "$work"
}

wait_for() {
	local what=$1 i
	shift
	for i in $(seq 1 90); do
		"$@" >/dev/null 2>&1 && return 0
		sleep 1
	done
	echo "Timed out waiting for $what" >&2
	exit 1
}

images() {
	local arch
	arch="$(docker version -f '{{.Server.Arch}}')"
	if [ -n "${REBUILD:-}" ] || ! docker image inspect $repo:$new $repo-lb:$new >/dev/null 2>&1; then
		say "Building this tree's images"
		docker build -q --build-arg VERSION=$new -t $repo:$new . >/dev/null
		docker build -q --build-arg VERSION=$new -t $repo-lb:$new lb >/dev/null
	fi
	if ! docker image inspect $repo:$old >/dev/null 2>&1 && { [ "$arch" != amd64 ] || ! docker pull -q $repo:$old; }; then
		say "Building $old, which has no $arch image"
		local src
		src="$(mktemp -d)"
		git archive $old | tar x -C "$src"
		docker build -q --build-arg VERSION=$old -t $repo:$old "$src" >/dev/null
		rm -rf "$src"
	fi
	local i
	for i in $npm_image $whoami $ingress $pebble $challtestsrv docker:dind; do
		docker image inspect "$i" >/dev/null 2>&1 || docker pull -q "$i" >/dev/null
	done
	docker image inspect $tools >/dev/null 2>&1 || docker build -q -t $tools - >/dev/null <<'DOCKER'
FROM docker:dind
RUN apk add --no-cache bash curl jq tar coreutils util-linux openssh openssl ufw iproute2 python3
DOCKER
	# A release that starts and dies at once, and a load balancer that does
	docker image inspect $repo:v9.9.8 >/dev/null 2>&1 && [ -z "${REBUILD:-}" ] || docker build -q -t $repo:v9.9.8 - >/dev/null <<DOCKER
FROM $repo:$new
RUN mv /app/docktrine-api /app/real && printf '#!/bin/sh\n# docktrine-migrate-npm-v1\n[ "\$1" = migrate-npm ] && exec /app/real "\$@"\nexit 1\n' >/app/docktrine-api && chmod +x /app/docktrine-api
DOCKER
	docker image inspect $repo-lb:broken >/dev/null 2>&1 && [ -z "${REBUILD:-}" ] || docker build -q -t $repo-lb:broken - >/dev/null <<DOCKER
FROM $repo-lb:$new
ENTRYPOINT ["/bin/false"]
DOCKER
}

# gateway: starts a gateway on the working volumes
gateway() {
	local h add=()
	for h in $hosts; do add+=(--add-host "$h.example.com:$gw_ip"); done
	docker rm -f $gw >/dev/null 2>&1 || true
	# Its own ranges: Docker's defaults inside would hide this machine's, and
	# its DNS with them
	docker run -d --privileged --name $gw --hostname gateway --network $net --ip $gw_ip "${add[@]}" \
		--add-host pebble:$pebble_ip -v $p-docker:/var/lib/docker -v $p-opt:/opt \
		$tools --bip 10.200.0.1/24 --default-address-pool base=10.201.0.0/16,size=24 >/dev/null
	wait_for "Docker on the gateway" gwx docker info
}

copy_volume() {
	docker volume rm "$2" >/dev/null 2>&1 || true
	docker run --rm --privileged --entrypoint sh -v "$1":/from -v "$2":/to $tools -c 'cp -a --reflink=auto /from/. /to/'
}

npm_api() { # METHOD PATH [JSON]
	gwx curl -fsS -X "$1" -H "Authorization: Bearer ${NPM_TOKEN:-}" -H 'Content-Type: application/json' ${3:+--data "$3"} "http://127.0.0.1:81/api$2"
}

npm_login() {
	NPM_TOKEN="$(npm_api POST /tokens "$(jq -nc --arg p "$npm_password" '{identity:"admin@example.com",secret:$p}')" | jq -r .token)"
}

# npm_host NAME FORWARD PORT [EXTRA JSON]: a proxy host with a certificate
npm_host() {
	npm_api POST /nginx/proxy-hosts "$(jq -nc --arg n "$1.example.com" --arg h "$2" --argjson port "$3" --argjson x "${4:-{\}}" '
		{domain_names:[$n],forward_scheme:"http",forward_host:$h,forward_port:$port,access_list_id:0,certificate_id:"new",ssl_forced:true,
		 caching_enabled:false,block_exploits:false,allow_websocket_upgrade:true,http2_support:true,hsts_enabled:false,hsts_subdomains:false,
		 advanced_config:"",locations:[],meta:{letsencrypt_email:"admin@example.com",letsencrypt_agree:true,dns_challenge:false}} + $x')" >/dev/null
}

network() {
	docker network inspect $net >/dev/null 2>&1 || docker network create --subnet $subnet $net >/dev/null
	mkdir -p "$work"
	docker rm -fv $p-pebble $p-dns $visitor >/dev/null 2>&1 || true
	cat >"$work/pebble.json" <<'JSON'
{"pebble": {"listenAddress": "0.0.0.0:14000", "managementListenAddress": "0.0.0.0:15000",
  "certificate": "test/certs/localhost/cert.pem", "privateKey": "test/certs/localhost/key.pem",
  "httpPort": 80, "tlsPort": 443, "ocspResponderURL": "", "externalAccountBindingRequired": false}}
JSON
	docker run -d --name $p-dns --network $net --ip $dns_ip $challtestsrv -defaultIPv4 $gw_ip -defaultIPv6 "" \
		-http01 "" -https01 "" -tlsalpn01 "" -doh "" >/dev/null
	docker run -d --name $p-pebble --network $net --ip $pebble_ip --network-alias pebble -e PEBBLE_VA_NOSLEEP=1 -e PEBBLE_WFE_NONCEREJECT=0 \
		-v "$work/pebble.json":/pebble.json:ro $pebble -config /pebble.json -dnsserver $dns_ip:8053 >/dev/null
	docker run -d --name $visitor --network $net --entrypoint sleep $tools infinity >/dev/null
	docker cp -q $p-pebble:/test/certs/pebble.minica.pem "$work/minica.pem"
	wait_for Pebble docker exec $visitor curl -fsSk https://pebble:15000/roots/0
	docker exec $visitor curl -fsSk https://pebble:15000/roots/0 >"$work/root.pem"
}

# base: the gateway every scenario starts from, as a v0.2.9 user has it
base() {
	if docker volume inspect $p-base-docker $p-base-opt >/dev/null 2>&1 && docker inspect $p-pebble $p-dns $visitor $node >/dev/null 2>&1 &&
		[ "$(docker inspect -f '{{.State.Running}}' $p-pebble $node | sort -u)" = true ]; then
		return 0
	fi
	say "Making the gateway every scenario starts from"
	clean
	network
	docker run -d --privileged --name $node --hostname node --network $net --ip $node_ip -v $p-node-docker:/var/lib/docker \
		$tools --bip 10.202.0.1/24 --default-address-pool base=10.203.0.0/16,size=24 >/dev/null
	gateway
	wait_for "Docker on the node" docker exec $node docker info
	docker save $npm_image $whoami $repo:$old $repo:$new $repo:v9.9.8 $repo-lb:$new $repo-lb:broken | gwx docker load >/dev/null
	# The node may not resolve Docker Hub from in there
	docker save $whoami $ingress | docker exec -i $node docker load >/dev/null

	echo "NPM..."
	gwx mkdir -p /opt/npm
	gwx sh -c 'cat >/opt/npm/minica.pem' <"$work/minica.pem"
	gwx sh -c 'cat >/opt/npm/docker-compose.yml' <<YML
# My reverse proxy
services:
  npm:
    image: $npm_image
    restart: unless-stopped
    ports:
      - '80:80' # web
      - '443:443'
      - '81:81'
    environment:
      LE_SERVER: https://pebble:14000/dir
      REQUESTS_CA_BUNDLE: /minica.pem
      DISABLE_IPV6: "true"
    extra_hosts:
      - "pebble:$pebble_ip"
    volumes:
      - ./data:/data
      - ./letsencrypt:/etc/letsencrypt
      - ./minica.pem:/minica.pem:ro
YML
	gwx sh -c "cd /opt/npm && docker compose up -d" >/dev/null 2>&1
	wait_for "NPM's API" gwx sh -c 'curl -fsS http://127.0.0.1:81/api/ | grep -q OK'
	NPM_TOKEN="$(npm_api POST /tokens '{"identity":"admin@example.com","secret":"changeme"}' | jq -r .token)"
	npm_api PUT /users/1/auth "$(jq -nc --arg p "$npm_password" '{type:"password",current:"changeme",secret:$p}')" >/dev/null
	npm_login

	echo "Docktrine $old..."
	git show $old:scripts/install-server.sh >"$work/install-$old.sh"
	docker cp -q "$work/install-$old.sh" $gw:/root/install-old.sh
	docker exec -e DOCKTRINE_NPM_PASSWORD="$npm_password" $gw bash /root/install-old.sh --version $old -y --no-auto-update \
		--url https://docktrine.example.com --npm-url http://npm:81 --npm-email admin@example.com \
		--letsencrypt-email admin@example.com --proxy-network npm_default >"$work/install-old.log" 2>&1 || { cat "$work/install-old.log"; exit 1; }
	gwx sh -c 'cat >/opt/docktrine/data/probe-roots.pem' <"$work/root.pem"
	gwx sh -c 'cat >>/opt/docktrine/.env' <<'ENV'
DOCKTRINE_LB_ACME_DIRECTORY=https://pebble:14000/dir
DOCKTRINE_LB_ACME_ROOTS=/data/minica.pem
DOCKTRINE_PROBE_ROOTS=/data/probe-roots.pem
ENV
	# Caddy trusts Pebble through a file in its data volume
	gwx sh -c "docker run --rm -i --entrypoint sh -v docktrine-lb-data:/data $repo:$new -c 'cat >/data/minica.pem'" <"$work/minica.pem"

	echo "The node, and an app on it..."
	docker exec $node sh -c 'ssh-keygen -A >/dev/null; passwd -u root >/dev/null 2>&1; mkdir -p -m 700 /root/.ssh; ln -sf /usr/local/bin/docker /usr/bin/docker; /usr/sbin/sshd'
	gwx sh -c 'cat /opt/docktrine/ssh/*.pub 2>/dev/null || { ssh-keygen -q -t ed25519 -N "" -f /opt/docktrine/ssh/id_ed25519 && cat /opt/docktrine/ssh/id_ed25519.pub; }' |
		docker exec -i $node sh -c 'cat >/root/.ssh/authorized_keys; chmod 600 /root/.ssh/authorized_keys'
	docker exec $node cat /etc/ssh/ssh_host_ed25519_key.pub | sed "s/^/$node_ip /" | gwx sh -c 'cat >>/opt/docktrine/ssh/known_hosts'
	gwx sh -c 'cd /opt/docktrine && docker compose up -d --force-recreate' >/dev/null 2>&1
	wait_for Docktrine gwx curl -fsS http://127.0.0.1:3000/healthz
	gwx sh -c 'docker cp docktrine:/app/cli/docktrine-linux-$(uname -m | sed "s/aarch64/arm64/;s/x86_64/amd64/") /opt/docktrine-cli' >/dev/null 2>&1
	dt_api POST /nodes "{\"name\":\"node1\",\"host\":\"ssh://root@$node_ip\",\"ingress_host\":\"$node_ip\",\"ingress_port\":8880}" >/dev/null
	dt_api POST /nodes/node1/ingress '{"port":8880}' >/dev/null
	gwx mkdir -p /opt/app
	gwx sh -c 'cat >/opt/app/docktrine.yaml' <<YML
app: shop
image: $whoami
environments:
  production:
    node: node1
    hostnames: [app.example.com]
    port: 80
YML
	gwx sh -c 'cd /opt/app && DOCKTRINE_API_URL=http://127.0.0.1:3000 DOCKTRINE_API_KEY=$(cat /opt/docktrine/data/initial-api-key) /opt/docktrine-cli deploy production' >"$work/deploy.log" 2>&1 ||
		{ cat "$work/deploy.log"; exit 1; }

	echo "Hosts that aren't Docktrine's..."
	npm_login
	gwx docker run -d --name wiki --restart unless-stopped -p 9001:80 --network npm_default $whoami --name wiki >/dev/null
	npm_host docktrine docktrine 3000 '{"advanced_config":"client_max_body_size 0;"}'
	npm_host wiki $gw_ip 9001
	npm_host photos $gw_ip 9001
	npm_host plainhttp $gw_ip 9001 '{"certificate_id":0,"ssl_forced":false,"meta":{}}'
	docker stop -t 20 $gw >/dev/null
	copy_volume $p-docker $p-base-docker
	copy_volume $p-opt $p-base-opt
}

# The hosts that have to stay on NPM
add_stayers() {
	npm_login
	local list cert
	npm_host conf $gw_ip 9001 '{"advanced_config":"add_header X-Lab yes;"}'
	npm_host loc $gw_ip 9001 "{\"locations\":[{\"path\":\"/x\",\"forward_scheme\":\"http\",\"forward_host\":\"$gw_ip\",\"forward_port\":9001,\"advanced_config\":\"\"}]}"
	list="$(npm_api POST /nginx/access-lists '{"name":"login","satisfy_any":true,"pass_auth":false,"items":[{"username":"u","password":"p"}],"clients":[]}' | jq .id)"
	npm_host login $gw_ip 9001 "{\"access_list_id\":$list}"
	npm_host tls docktrine.example.com 443 '{"forward_scheme":"https"}'
	npm_host name wiki 80
	gwx sh -c 'cd /tmp && openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=own.example.com -addext subjectAltName=DNS:own.example.com -keyout k.pem -out c.pem 2>/dev/null'
	cert="$(npm_api POST /nginx/certificates '{"provider":"other","nice_name":"own"}' | jq .id)"
	gwx sh -c "curl -fsS -H 'Authorization: Bearer $NPM_TOKEN' -F certificate=@/tmp/c.pem -F certificate_key=@/tmp/k.pem http://127.0.0.1:81/api/nginx/certificates/$cert/upload" >/dev/null
	npm_host own $gw_ip 9001 "{\"certificate_id\":$cert,\"meta\":{}}"
	npm_api POST /nginx/redirection-hosts '{"domain_names":["old.example.com"],"forward_scheme":"https","forward_domain_name":"wiki.example.com","forward_http_code":301,"preserve_path":true,"certificate_id":0,"ssl_forced":false,"block_exploits":false,"advanced_config":"","meta":{}}' >/dev/null
	npm_api POST /nginx/dead-hosts '{"domain_names":["gone.example.com"],"certificate_id":0,"ssl_forced":false,"advanced_config":"","meta":{}}' >/dev/null
}

dt_api() { # METHOD PATH [JSON]
	gwx sh -c "curl -fsS -X $1 -H \"X-API-Key: \$(cat /opt/docktrine/data/initial-api-key)\" -H 'Content-Type: application/json' ${3:+--data @-} http://127.0.0.1:3000/api$2" <<<"${3:-}"
}

# fresh: back to the start
fresh() {
	docker rm -f $gw >/dev/null 2>&1 || true
	copy_volume $p-base-docker $p-docker
	copy_volume $p-base-opt $p-opt
	gateway
	sed "s/^DOCKTRINE_VERSION=\"\"/DOCKTRINE_VERSION=\"$new\"/" scripts/install-server.sh >"$work/install.sh"
	docker cp -q "$work/install.sh" $gw:/root/install.sh
	wait_for Docktrine gwx curl -fsS http://127.0.0.1:3000/healthz
	wait_for "NPM's API" gwx sh -c 'curl -fsS http://127.0.0.1:81/api/ | grep -q OK'
	wait_for "every site" answers
}

migrate() { # ARGS...
	gwx bash /root/install.sh "$@" </dev/null >"$work/out.log" 2>&1
}
go=(--migrate-npm -y --allow-docker-socket)

visit() { # URL [CURL ARGS]: the status, from another machine
	local host=${1#*://}
	host=${host%%/*}
	docker exec $visitor curl -s -o /dev/null -w '%{http_code}' --max-time 5 --cacert /root.pem --resolve "$host:443:$gw_ip" --resolve "$host:80:$gw_ip" "$@"
}

# answers: what worked at the start works, for someone outside
answers() {
	docker cp -q "$work/root.pem" $visitor:/root.pem
	local h
	for h in docktrine app wiki photos; do
		[ "$(visit https://$h.example.com/)" = 200 ] || { echo "$h.example.com: $(visit https://$h.example.com/)" >&2; return 1; }
	done
	case "$(visit http://plainhttp.example.com/)" in 200) ;; *) return 1 ;; esac
}
sites() { answers || fail "a site doesn't answer"; }

holder() { gwx sh -c "ss -Hltnp 'sport = :443'" | sed -n 's/.*(("\([^"]*\)".*/\1/p' | sort -u | head -1; }
on_lb() { # HOST...: served by the load balancer, not NPM
	local h
	for h in "$@"; do
		dt_api GET /routes | jq -e --arg h "$h.example.com" 'any(.[]; .enabled and (.hostnames | index($h)))' >/dev/null || fail "$h isn't on the load balancer"
	done
}
on_npm() {
	local h
	for h in "$@"; do
		! dt_api GET /routes | jq -e --arg h "$h.example.com" 'any(.[]; .enabled and (.hostnames | index($h)))' >/dev/null || fail "$h isn't on NPM"
	done
}
npm_in_front() {
	[ "$(holder)" = docker-proxy ] || fail "NPM doesn't have port 443: $(holder)"
	[ "$(gwx docker inspect -f '{{.State.Running}}' docktrine-lb 2>/dev/null)" != true ] || fail "the load balancer still runs"
}
no_key_left() {
	! dt_api GET /keys | grep -q 'migrate-npm' || fail "the temporary API key is still there"
}
no_secrets() {
	if gwx grep -rlF "$npm_password" /opt/docktrine/migrate-npm /var/log/docktrine-install.log 2>/dev/null | grep -v '/env\.' ||
		grep -F "$npm_password" "$work/out.log" || gwx grep -rqE 'dkt_[A-Za-z0-9_-]{20,}' /opt/docktrine/migrate-npm/run.log /var/log/docktrine-install.log; then
		fail "NPM's password or a key was written down"
	fi
}
said() { grep -qF -- "$1" "$work/out.log" || { tail -30 "$work/out.log"; fail "it didn't say: $1"; }; }
must() { migrate "$@" || { tail -40 "$work/out.log"; fail "exit $?: $*"; }; }
must_not() { ! migrate "$@" || { tail -40 "$work/out.log"; fail "should have failed: $*"; }; }

# fingerprint: everything a check mustn't change
fingerprint() {
	gwx sh -c 'cd /opt && find . -type f ! -path "./npm/data/logs/*" ! -path "./npm/data/database.sqlite*" ! -path "./docktrine/data/docktrine.db*" ! -path "./npm/letsencrypt/*" -exec sha256sum {} + | sort -k2
		docker ps -a --no-trunc --format "{{.ID}} {{.Names}} {{.Ports}}" | sort
		docker inspect -f "{{.Name}} {{.State.StartedAt}} {{json .HostConfig.Mounts}}" $(docker ps -aq) | sort
		docker volume ls -q | sort; docker network ls -q | sort; ufw status'
	dt_api GET /keys | jq -c '[.[] | {id,name}]'
}

# poll / polled: asks for a hostname every 0.1s from outside, then says
# how long the longest gap was
poll() {
	docker exec -d $visitor bash -c "rm -f /poll-$1; while :; do c=\$(curl -s -o /dev/null -w '%{http_code}' --max-time 1 --cacert /root.pem --resolve $1.example.com:443:$gw_ip https://$1.example.com/); echo \"\$(date +%s.%N) \$c\" >>/poll-$1; sleep 0.1; done"
}
polled() {
	docker exec $visitor pkill -f "poll-$1" || true
	docker exec $visitor python3 -c '
import sys
rows=[l.split() for l in open(sys.argv[1]) if len(l.split())==2]
last=None; gaps=[]; bad=0
for t,c in rows:
    t=float(t)
    if c=="200":
        if bad: gaps.append((t-last, last-float(rows[0][0])))
        last=t; bad=0
    elif last: bad+=1
if bad: gaps.append((float("inf"),0))
print("%d requests, gaps: %s" % (len(rows), ", ".join("%.1fs (at %.0fs)"%g for g in gaps) or "none"))
' "/poll-$1" | sed "s/^/    $1: /"
}

# ---------------------------------------------------------------- scenarios

s_full() { # v0.2.9 to everything on the load balancer, then NPM retired
	local h
	for h in app wiki photos; do poll $h; done
	must "${go[@]}"
	for h in app wiki photos; do polled $h; done
	sites
	on_lb app wiki photos plainhttp
	[ "$(holder)" = caddy ] || fail "port 443 is $(holder)'s"
	[ "$(dt_api GET /lb/settings | jq -r .router)" = lb ] || fail "the router isn't lb"
	[ "$(dt_api GET /nodes | jq -r '.[].name' | xargs)" = node1 ] || fail "the gateway became a node"
	gwx grep -q '^DOCKTRINE_LOCAL_NODE=false' /opt/docktrine/.env || fail "DOCKTRINE_LOCAL_NODE isn't false"
	gwx docker port npm-npm-1 81/tcp | grep -q '0.0.0.0:81' || fail "NPM's admin port moved"
	no_key_left
	no_secrets
	must "${go[@]}" # again: nothing to do
	sites
	must --retire-npm -y
	sites
	[ "$(gwx docker inspect -f '{{.State.Running}}' npm-npm-1)" = false ] || fail "NPM still runs"
	! gwx grep -q "^DOCKTRINE_NPM_PASSWORD=." /opt/docktrine/.env || fail "NPM's password is still in .env"
	# And all the way back from there
	must --migrate-npm-undo -y
	npm_in_front
	sites
	no_key_left
}

s_check() { # --check changes nothing
	fingerprint >"$work/before"
	must --migrate-npm --check
	fingerprint >"$work/after"
	diff "$work/before" "$work/after" || fail "the check changed something"
	said "wiki.example.com"
	said "Ready. Nothing was changed"
	must_not --migrate-npm -y # no --allow-docker-socket
	must_not --migrate-npm --allow-docker-socket # nobody to ask
	gwx rm -rf /opt/docktrine/migrate-npm
	fingerprint >"$work/after"
	diff "$work/before" "$work/after" || fail "a refusal changed something"
	no_secrets
}

s_upgrade_only() { # a plain upgrade leaves NPM and the load balancer alone
	local npm
	npm="$(gwx sh -c 'docker inspect -f "{{.Id}} {{.State.StartedAt}}" npm-npm-1; sha256sum /opt/npm/docker-compose.yml /opt/docktrine/docker-compose.yml')"
	must --upgrade $new
	[ "$npm" = "$(gwx sh -c 'docker inspect -f "{{.Id}} {{.State.StartedAt}}" npm-npm-1; sha256sum /opt/npm/docker-compose.yml /opt/docktrine/docker-compose.yml')" ] || fail "the upgrade changed NPM or a compose file"
	[ "$(dt_api GET /lb/settings | jq -r '.router + (.npm_https // "")')" = npm ] || fail "the upgrade changed the router"
	! gwx test -e /opt/docktrine/migrate-npm || fail "the upgrade left migration files"
	npm_in_front
	sites
}

s_upgrade_fails() { # a release that doesn't start
	must_not "${go[@]}" --version v9.9.8
	said "it's back on v0.2.9"
	gwx grep -q "^DOCKTRINE_IMAGE=$repo:$old" /opt/docktrine/.env || fail "Docktrine isn't back on $old"
	npm_in_front
	sites
	must "${go[@]}"
	sites
	on_lb app wiki photos
}

s_lb_fails() { # the load balancer's container doesn't stay up
	gwx sh -c "echo DOCKTRINE_LB_IMAGE=$repo-lb:broken >>/opt/docktrine/.env && cd /opt/docktrine && docker compose up -d" >/dev/null 2>&1
	wait_for Docktrine gwx curl -fsS http://127.0.0.1:3000/healthz
	poll wiki
	must_not "${go[@]}"
	polled wiki
	said "The load balancer didn't start"
	npm_in_front
	sites
	no_key_left
}

s_host_worse() { # one hostname answers worse once it moves
	# Only NPM is let in, so the load balancer gets a 403
	gwx sh -c 'cat >/opt/picky.py' <<'PY'
import http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        ok = 'x-forwarded-scheme' in self.headers  # NPM sends it, Caddy doesn't
        self.send_response(200 if ok else 403); self.end_headers(); self.wfile.write(b'hi')
http.server.ThreadingHTTPServer(('0.0.0.0', 9002), H).serve_forever()
PY
	docker exec -d $gw python3 /opt/picky.py
	npm_login
	npm_host conf $gw_ip 9002
	must "${go[@]}"
	said "it answers 403 instead of 200"
	on_npm conf
	on_lb app wiki photos
	sites
	[ "$(visit https://conf.example.com/)" = 200 ] || fail "conf doesn't answer on NPM"
}

s_cert_fails() { # no certificate for one hostname
	# NPM got its certificate; the CA can't reach it any more
	docker exec $visitor curl -fsS -X POST -d '{"host":"photos.example.com.","addresses":["172.30.213.99"]}' http://$dns_ip:8055/add-a >/dev/null
	must "${go[@]}"
	docker exec $visitor curl -fsS -X POST -d '{"host":"photos.example.com."}' http://$dns_ip:8055/clear-a >/dev/null
	said "photos.example.com stays on NPM"
	on_npm photos
	on_lb app wiki
	sites
	must "${go[@]}" # fixed: a second run moves it
	on_lb photos
	sites
}

# kill_at PATTERN: kill -9 the migration once its log matches, then look,
# then run it again
kill_at() {
	fresh_if_needed
	echo "  killed at: $1"
	docker exec -d $gw sh -c 'setsid bash /root/install.sh --migrate-npm -y --allow-docker-socket >/root/killed.log 2>&1 </dev/null'
	local i
	for i in $(seq 1 1500); do
		! gwx sh -c "$1" >/dev/null 2>&1 || break
		sleep 0.1
	done
	[ "$i" -lt 1500 ] || fail "never got to: $1"
	gwx sh -c 'pkill -9 -f /root/install.sh; pkill -9 -f "docker compose"; pkill -9 -f docker-compose; docker kill docktrine-migrate-npm' >/dev/null 2>&1 || true
	echo "    stage $(gwx sed -n 's/^stage=//p' /opt/docktrine/migrate-npm/state 2>/dev/null | tail -1), $(answers 2>&1 && echo every site answers || echo "(until the next run)")"
	must "${go[@]}"
	sites
	on_lb app wiki photos plainhttp
	no_key_left
	USED=1
}
fresh_if_needed() { [ -z "${USED:-}" ] || fresh; }

s_killed() { # kill -9 during each stage, then run it again
	local st=/opt/docktrine/migrate-npm/state
	USED=""
	kill_at "test -s /opt/docktrine/migrate-npm/plan.json"
	kill_at "grep -q ^stage=upgrading $st"
	kill_at "grep -q ^backup=/ $st"
	kill_at "grep -q ^stage=mounts $st"
	kill_at "grep -q ^stage=switching $st"
	kill_at "grep -q ^stage=switching $st && ss -Hltn 'sport = :8443' | grep -q ."
	kill_at "grep -q ^stage=switching $st && docker inspect docktrine-lb"
	kill_at "grep -q ^stage=behind $st"
	kill_at "grep -q '\"moving\"' /opt/docktrine/migrate-npm/moves.json"
}

s_killed_back() { # kill -9 during the way back and while retiring, then again
	local st=/opt/docktrine/migrate-npm/state at
	for at in "--migrate-npm-undo:grep -q ^stage=undoing $st" \
		"--migrate-npm-undo:grep -q ^stage=undoing $st && ! docker ps --format {{.Names}} | grep -q docktrine-lb" \
		"--retire-npm:grep -q ^stage=retiring $st" \
		"--retire-npm:grep -q ^stage=retiring $st && grep -q '^DOCKTRINE_NPM_URL=$' /opt/docktrine/.env"; do
		[ -z "${USED:-}" ] || fresh
		USED=1
		must "${go[@]}"
		echo "  ${at%%:*} killed at: ${at#*:}"
		docker exec -d $gw sh -c "setsid bash /root/install.sh ${at%%:*} -y >/root/killed.log 2>&1 </dev/null"
		local i
		for i in $(seq 1 600); do
			! gwx sh -c "${at#*:}" >/dev/null 2>&1 || break
			sleep 0.05
		done
		[ "$i" -lt 600 ] || fail "never got there"
		gwx sh -c 'pkill -9 -f /root/install.sh; pkill -9 -f "docker compose"; pkill -9 -f docker-compose; docker kill docktrine-migrate-npm' >/dev/null 2>&1 || true
		echo "    $(answers 2>&1 && echo every site answers || echo "(until the next run)")"
		must "${at%%:*}" -y
		sites
		no_key_left
		case "$at" in --migrate*) npm_in_front ;; *) on_lb app wiki photos ;; esac
	done
}

s_terminal() { # its questions, and Ctrl-C, on a real terminal
	gwx sh -c 'cat >/root/drive.py' <<'PY'
import os, pty, sys, time, select
stop = sys.argv[1] == 'stop'
answers = [('Docker socket in Docktrine? [y/N]', 'n' if sys.argv[1] == 'no' else 'y'), ('Go ahead? [Y/n]', 'y'), ('to the load balancer? [Y/n]', 'y')]
pid, fd = pty.fork()
if pid == 0:
    os.execvp('bash', ['bash', '/root/install.sh', '--migrate-npm'])
seen, at, end = '', 0, time.time() + 300
while time.time() < end:
    try:
        r, _, _ = select.select([fd], [], [], 1)
        if not r: continue
        data = os.read(fd, 4096).decode(errors='replace')
    except OSError:
        break
    seen += data; sys.stdout.write(data); sys.stdout.flush()
    for i, (q, a) in enumerate(answers):
        j = seen.find(q, at)
        if j >= 0:
            at = j + len(q); os.write(fd, (a + '\n').encode())
    if stop and 'Switching over' in seen:
        stop = False; time.sleep(1); os.write(fd, b'\x03')
sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]))
PY
	! gwx python3 /root/drive.py no >"$work/out.log" 2>&1 || fail "no to the socket went ahead"
	npm_in_front
	! gwx python3 /root/drive.py stop >"$work/out.log" 2>&1 || fail "Ctrl-C did nothing"
	said "Putting NPM back"
	npm_in_front
	sites
	no_key_left
	gwx python3 /root/drive.py go >"$work/out.log" 2>&1 || { tail -40 "$work/out.log"; fail "on a terminal"; }
	on_lb app wiki photos
	[ "$(dt_api GET /lb/settings | jq -r .router)" = lb ] || fail "the router isn't lb"
	sites
}

s_stopped() { # Ctrl-C (TERM) during the switch-over puts NPM back by itself
	docker exec -d $gw sh -c 'bash /root/install.sh --migrate-npm -y --allow-docker-socket >/root/killed.log 2>&1 </dev/null; echo $? >/root/status'
	wait_for "the switch-over" gwx grep -q ^stage=switching /opt/docktrine/migrate-npm/state
	gwx sh -c 'kill -TERM $(pgrep -o -f "^bash /root/install.sh")'
	wait_for "it to stop" gwx test -s /root/status
	[ "$(gwx cat /root/status)" != 0 ] || fail "it said it worked"
	npm_in_front
	sites
	no_key_left
	must "${go[@]}"
	sites
}

s_hangup() { # its terminal goes away: the work goes on
	docker exec -d $gw sh -c 'bash /root/install.sh --migrate-npm -y --allow-docker-socket >/root/killed.log 2>&1 </dev/null'
	wait_for "the switch-over" gwx grep -q ^stage=switching /opt/docktrine/migrate-npm/state
	gwx sh -c 'kill -9 $(pgrep -o -f "^bash /root/install.sh")'
	wait_for "the moves" gwx grep -q 'Moved 4' /opt/docktrine/migrate-npm/run.log
	sites
	on_lb app wiki photos
}

s_undo() { # the way back, after some and after all hostnames moved
	must "${go[@]}" --only wiki.example.com
	on_lb wiki
	on_npm app photos
	must_not --retire-npm -y
	said "NPM still serves"
	poll photos
	must --migrate-npm-undo -y
	polled photos
	npm_in_front
	sites
	no_key_left
	! gwx grep -q docker.sock /opt/docktrine/docker-compose.yml || fail "the socket is still there"
	gwx cmp /opt/npm/docker-compose.yml /opt/docktrine/migrate-npm/npm-compose.before || fail "NPM's compose file isn't as it was"
	echo "  and after all of them"
	must "${go[@]}"
	on_lb app wiki photos
	must --migrate-npm-undo -y
	npm_in_front
	sites
}

s_stayers() { # each kind of host that has to stay on NPM
	add_stayers
	must "${go[@]}"
	on_lb app wiki photos plainhttp
	on_npm conf loc login tls own name old gone
	said "custom nginx configuration"
	said "custom locations"
	said "an access list"
	said "its destination speaks HTTPS"
	said "an uploaded certificate"
	said "a name only Docker resolves"
	said "a redirection host"
	said "a 404 host"
	sites
	[ "$(visit https://login.example.com/)" = 401 ] || fail "login: $(visit https://login.example.com/)"
	[ "$(visit https://own.example.com/ -k)" = 200 ] || fail "own doesn't answer"
	[ "$(visit http://old.example.com/)" = 301 ] || fail "old doesn't redirect"
	must_not --retire-npm -y
}

s_ip_list() { # an access list by address refuses the switch-over
	npm_login
	local list
	list="$(npm_api POST /nginx/access-lists '{"name":"office","satisfy_any":false,"pass_auth":false,"items":[],"clients":[{"address":"172.30.213.0/24","directive":"allow"}]}' | jq .id)"
	npm_host conf $gw_ip 9001 "{\"access_list_id\":$list}"
	must_not "${go[@]}"
	said "allows or refuses visitors by address"
	npm_in_front
	gwx grep -q "^DOCKTRINE_IMAGE=$repo:$old" /opt/docktrine/.env || fail "Docktrine was upgraded"
	sites
}

s_docker_run() { # NPM started with docker run
	gwx sh -c "cd /opt/npm && docker compose down >/dev/null 2>&1; docker network create npm_default >/dev/null 2>&1
		docker run -d --name npm --network npm_default --restart unless-stopped -p 80:80 -p 443:443 -p 81:81 -v /opt/npm/data:/data -v /opt/npm/letsencrypt:/etc/letsencrypt $npm_image && cd /opt/docktrine && docker compose up -d --force-recreate" >/dev/null 2>&1
	wait_for "every site" answers
	fingerprint >"$work/before"
	must_not "${go[@]}"
	said "NPM wasn't started by Docker Compose"
	said "127.0.0.1:8080:80"
	gwx rm -rf /opt/docktrine/migrate-npm
	fingerprint >"$work/after"
	diff "$work/before" "$work/after" || fail "it changed something"
	sites
}

s_firewall() { # ufw on, which Docker's published ports bypass
	gwx sh -c 'ufw allow 9001/tcp && ufw allow 81/tcp && ufw allow in on docker0 && ufw --force enable' >/dev/null 2>&1 || { echo "  (ufw doesn't run here: skipped)"; return 0; }
	gwx ufw status | grep -q active
	sites
	must "${go[@]}"
	gwx ufw status | grep -q '^80/tcp' || fail "port 80 isn't open in ufw"
	sites
	on_lb app wiki
	# The rules are what lets visitors in
	gwx sh -c 'ufw delete allow 80/tcp; ufw delete allow 443/tcp' >/dev/null 2>&1
	[ "$(visit https://wiki.example.com/)" = 000 ] || fail "ufw doesn't filter here, so this showed nothing"
}

all="full check upgrade_only upgrade_fails lb_fails host_worse cert_fails killed killed_back terminal stopped hangup undo stayers ip_list docker_run firewall"

case "${1:-}" in
clean) clean; exit 0 ;;
list) echo "$all" | tr ' ' '\n'; exit 0 ;;
esac
images
base
results=()
for s in ${*:-$all}; do
	say "$s"
	start=$SECONDS
	fresh
	# In a subshell, which the first fail ends
	if ("s_$s"); then
		results+=("ok    $s ($((SECONDS - start))s)")
	else
		results+=("FAIL  $s ($((SECONDS - start))s)")
		cp "$work/out.log" "$work/$s.log" 2>/dev/null || true
		failed=1
	fi
	printf '%s\n' "${results[-1]}"
done
[ -n "${KEEP:-}" ] || docker rm -f $gw >/dev/null 2>&1
say Results
printf '%s\n' "${results[@]}"
[ -z "${failed:-}" ]
