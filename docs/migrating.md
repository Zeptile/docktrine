# Migrating an existing install

Docktrine now has its own [load balancer](routes.md), a
[private network](network.md) between nodes, TCP and UDP routes, and
[replicas](manifest.md#replicas). This guide takes an install from before
them (v0.2.9 or older) to any of those, one step at a time, each with a check
and a way back. A new install doesn't need it: the
[installer](../deploy/README.md) sets the load balancer up.

**Upgrading turns none of this on.** Your proxy keeps ports 80 and 443, your
nodes stay on SSH and no container is restarted. That's true of
[automatic updates](../deploy/README.md#automatic-updates) too. You can stop
after step 1 and stay there.

| You have | Do |
| --- | --- |
| Nginx Proxy Manager (NPM), from a compose file | [The installer does it](#from-npm-with-the-installer): steps 1, 2 and 3A |
| NPM started another way (`docker run`, Portainer) | Steps 1, 2 and [3A](#3a-from-nginx-proxy-manager) by hand |
| A proxy of your own (Caddy, Traefik, nginx) on the gateway | Steps 1, 2 and [3B](#3b-from-a-proxy-of-your-own) |
| Nothing on 80 and 443 | Steps 1, 2 and [3C](#3c-nothing-on-80-and-443) |
| Nodes behind NAT or SSH tunnels | Then [step 4](#4-move-nodes-to-the-private-network) |
| Databases or other ports published on nodes | Then [step 5](#5-move-published-ports-to-the-gateway) |
| An app that should survive losing a node | Then [step 6](#6-run-an-app-on-several-nodes) |
| Apps that reach each other through private routes (`10.88.0.1:5432`) | [Moving off private routes](#moving-off-private-routes) |

The order matters: replicas need the load balancer and the network, and apps'
TCP and UDP routes on other nodes need the network.

## From NPM, with the installer

The recommended way off NPM, when one compose file on the gateway describes
it. Look first; this changes nothing, though it downloads the new release's
image (about 300 MB):

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash -s -- --migrate-npm --check
```

It lists every hostname, whether it can move by itself and if not why, and
checks DNS, ports, the firewall, the load balancer's image and NPM's compose
file. Then, at a quiet hour, the same without `--check`:

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash -s -- --migrate-npm
```

1. **It asks** before changing anything, and separately before mounting the
   gateway's Docker socket in Docktrine: that amounts to root on the gateway
   for whoever controls Docktrine. With `-y` or no terminal, that yes has to
   be `--allow-docker-socket`.
2. **It upgrades Docktrine** if needed, after a backup, and goes back by
   itself if the new release doesn't start.
3. **It puts NPM behind the load balancer**: the mounts, ports 80 and 443 in
   ufw or firewalld, then NPM's ports to `127.0.0.1:8080` and `:8443` (or the
   next free ones). Every hostname is down for a few seconds. Each one is
   then compared with how it answered before, and if any is worse, NPM gets
   its ports back.
4. **It moves hostnames one at a time**, ones that aren't Docktrine apps
   first. New connections to each can fail for about 5 seconds, until its
   certificate arrives. One that answers worse goes back to NPM; two in a row
   stop the run. `--skip shop.example.com` leaves one for later, such as
   anything that takes payments, and `--only` moves just the ones you name.
5. **It offers to send new deploys to the load balancer**, once every app's
   hostname has moved.

"Answers" means the status, where it redirects, the page's title and the
certificate, at `/`. Have a look at your sites yourself too.

**Run it again** to carry on: after fixing what kept a hostname on NPM, or
after it was interrupted. Closing the terminal doesn't stop it
(`/opt/docktrine/migrate-npm/run.log` has its output). Ctrl-C does, and it
first puts back what it was in the middle of. If it was killed outright while
the ports changed hands, hostnames can be down until the next run, which
repairs that before anything else.

**What stays on NPM**, and what each needs:

| Host | Needs |
| --- | --- |
| Custom nginx configuration or locations | Routes made by hand: [Custom routes](routes.md#custom-routes) |
| An access list with passwords | A route with basic auth: NPM doesn't give the passwords out |
| A destination over HTTPS | Plain HTTP from the destination: the load balancer doesn't forward over HTTPS yet |
| An uploaded certificate | Uploading it again (`docktrine routes certs add`), and a route that uses it |
| A destination only Docker resolves, or only NPM's container reaches | Its port published on `127.0.0.1`, and a route to that |
| A wildcard, or DNS that isn't at the gateway | [DNS-01](routes.md#certificates), or the DNS record |
| Redirection and 404 hosts | A route with `options.redirect`; nothing |

**It refuses to start** while any host allows or refuses visitors by address,
in an access list or in its nginx configuration: behind the load balancer NPM
sees every visitor as `127.0.0.1`, so those rules stop working. It also
refuses when Docktrine's NPM user can't see every host. In NPM, under Users,
give that user **All items** and at least **View only** on each kind.

**Way back**, whenever NPM's container still exists, even retired:

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash -s -- --migrate-npm-undo
```

NPM gets ports 80 and 443 again and the load balancer stops. It lists
hostnames NPM never had, which stop working, before asking. Docktrine isn't
downgraded, since the old database wouldn't have what was deployed since; it
offers to take the Docker socket out again. Firewall rules stay.

**Retire NPM** once nothing is left on it and you've had a few quiet days:

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash -s -- --retire-npm
```

It's refused while any enabled host or stream is still on NPM. It stops NPM,
keeping its container and volumes, and takes its sign-in out of `.env`.

The rest of this page is the same by hand, for setups the installer can't
handle, and what comes after.

## Before you start

- **A way in that doesn't use your proxy.** Docktrine listens on
  `127.0.0.1:3000` on the gateway, so keep this open throughout, and use
  `http://localhost:3000`:

  ```sh
  ssh -L 3000:127.0.0.1:3000 <gateway>
  ```

- **An admin API key** (Access, API keys), in a root shell on the gateway:

  ```sh
  read -rs KEY     # paste it
  api() { curl -fsS -H "X-API-Key: $KEY" -H 'Content-Type: application/json' "$@"; }
  A=http://127.0.0.1:3000/api
  ```

  If `DOCKTRINE_LISTEN` in `/opt/docktrine/.env` isn't `127.0.0.1:3000`, use
  its address here and in the tunnel.

- **DNS and firewalls.** Every hostname must point at the gateway. Any
  firewall in front of it must let TCP 80 and 443 in, since Let's Encrypt
  checks over port 80.
- **A quiet hour** for step 3: every hostname is down for a few seconds
  while the ports change hands.
- **arm64 machines** need a release whose arm64 images were published:
  `docker manifest inspect ghcr.io/zeptile/docktrine-lb:vX.Y.Z` (and
  `docktrine-wg`) lists the platforms.

## 1. Upgrade

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash -s -- --upgrade
```

It backs up `data/` and `.env` first. Then get the matching CLI on the
gateway:

```sh
docker cp docktrine:/app/cli/docktrine-linux-amd64 /usr/local/bin/docktrine   # or -arm64
export DOCKTRINE_API_URL=http://127.0.0.1:3000 DOCKTRINE_API_KEY=$KEY
```

**Check:**

```sh
docktrine version                                # the same version on both lines
api $A/lb/settings | jq '{router, npm_https}'    # "npm" and null: the load balancer is off
docktrine network status                         # the network is off
docktrine status --all                           # every environment, with 1 replica
docker ps --format '{{.Names}}' | grep -E 'docktrine-(lb|wg)'   # nothing
```

`router` says `npm` on every upgraded install, whether you use NPM or not: it
means Docktrine's load balancer isn't in charge.

**Way back:** [restore the backup](../deploy/README.md#upgrades-and-backups).
An older release refuses the upgraded database, so changing the image alone
isn't enough. Once you've turned something on, read
[Going back to an older release](#going-back-to-an-older-release) first.

## 2. Add the mounts

Docktrine runs the load balancer and the network's agent as containers on the
gateway, so it needs the gateway's Docker socket and a volume for the load
balancer's admin socket. Upgrades never touch your `docker-compose.yml`, so
add them by hand.

Access to the Docker socket is root on the gateway: from here on, whoever
controls Docktrine controls that machine, not only the nodes.

```sh
cd /opt/docktrine && cp docker-compose.yml docker-compose.yml.before-lb
```

```yaml
services:
  docktrine:
    volumes:
      # keep the ones already there
      - /var/run/docker.sock:/var/run/docker.sock
      - docktrine-lb-admin:/run/docktrine-lb
    extra_hosts:               # already there unless you wrote the file by hand
      - "host.docker.internal:host-gateway"

volumes:
  docktrine-lb-admin:
    name: docktrine-lb-admin
```

**Is the gateway one of your nodes?** With the socket mounted, Docktrine can
add a node called `local`. If apps don't run on the gateway, or it's already a
node over SSH, put `DOCKTRINE_LOCAL_NODE=false` in `.env`. If you already use
the `local` node, leave it out.

```sh
docker compose up -d
```

Docktrine restarts; apps don't.

**Open the host's firewall.** Ports that Docker publishes bypass ufw and
firewalld, so your proxy may work today without any rule. The load balancer
uses the host's network and doesn't bypass them: without these rules every
hostname goes down in step 3.

```sh
ufw status                                   # if it's active:
ufw allow 80/tcp && ufw allow 443/tcp
# or: firewall-cmd --permanent --add-port=80/tcp --add-port=443/tcp && firewall-cmd --reload
```

**Check:** `docker compose ps` says healthy, and `docktrine nodes list` shows
the nodes you had.

**Way back:** put `docker-compose.yml.before-lb` back, and
`docker compose up -d`.

## 3A. From Nginx Proxy Manager

[The installer](#from-npm-with-the-installer) does this and the steps before
it. By hand:

The load balancer takes 80 and 443 and passes every hostname it has no route
for to NPM, still encrypted, so NPM keeps serving them with its own
certificates. Then you move hostnames over one at a time. The **Migrate from
NPM** screen (under Routes) does the same from the browser.

### Look first

- **NPM's compose file.** You'll change its ports. If NPM was started with
  `docker run`, write the full command down first (`docker inspect` has it).
- **Destinations only Docker can resolve.** The load balancer runs on the
  host's network, where a container's name (`wiki:3000`) means nothing. For
  each destination in NPM, on the gateway:

  ```sh
  getent hosts <destination> || echo "only Docker resolves this"
  ```

  Docktrine apps are fine: their routes go to the node's ingress. Anything
  else needs a port on loopback (`127.0.0.1:<port>:<port>`) before it moves.
- **Access lists by address.** While NPM is behind the load balancer it sees
  every visitor as `127.0.0.1`, so its IP rules stop working. Recreate those
  hostnames as routes with **Allowed addresses** and move them first.
- **Uploaded certificates** aren't copied. Upload them again
  (`docktrine routes certs add`), or let Caddy get new ones.
- **Cloudflare's proxy** in "Flexible" mode loops, because the load balancer
  redirects HTTP to HTTPS. Use "Full (strict)".

### Put NPM behind the load balancer

Pull the image first, so the gap is only the switch:

```sh
docker pull ghcr.io/zeptile/docktrine-lb:vX.Y.Z      # the version you upgraded to
api -X PATCH $A/lb/settings -d '{"acme_email":"you@example.com"}' | jq .acme_email
cd <NPM's compose directory> && cp docker-compose.yml docker-compose.yml.before-lb
```

In NPM's compose file, move its ports to loopback and leave the admin port
alone:

```yaml
    ports:
      - "127.0.0.1:8080:80"
      - "127.0.0.1:8443:443"
      - "81:81"                # whatever it was
```

Then both together. The outage starts with the first command, and took about
4 seconds when we rehearsed it:

```sh
docker compose up -d &&
  api -X PATCH $A/lb/settings -d '{"npm_http":"127.0.0.1:8080","npm_https":"127.0.0.1:8443"}' | jq '{npm_http, npm_https}'
```

**Check:**

```sh
docktrine lb status                       # live, in sync, NPM behind it
ss -ltnp | grep -E ':(80|443)\b'          # caddy, not docker-proxy
```

Open a few sites: they still have NPM's certificates. Docktrine's own hostname
is the exception: it's on the load balancer from the start, with a new
certificate within seconds.

**Way back**, from here or any later point before NPM is gone:

```sh
api -X PATCH $A/lb/settings -d '{"router":"npm","npm_http":"","npm_https":""}'
docker stop docktrine-lb
cd <NPM's compose directory> && cp docker-compose.yml.before-lb docker-compose.yml && docker compose up -d
```

NPM still has every proxy host and certificate, moved hostnames included.
Hostnames first deployed after the router became `lb`, and apps with
replicas, have none there: deploy those again (with one replica) afterwards.

### Import, then move hostnames

```sh
docktrine routes import              # a preview: read the notes
docktrine routes import --apply      # creates routes for hosts that aren't Docktrine apps, switched off
```

Hosts with custom nginx configuration, custom locations, access lists, HTTPS
upstreams or a container's name as the destination are flagged and stay on
NPM. Make their routes by hand (`docktrine routes add ... --disabled`).

Then, least important first, one hostname at a time:

```sh
docktrine routes move <hostname> lb --dry-run
docktrine routes move <hostname> lb
docktrine routes test https://<hostname>/
docktrine routes certs --check | grep <hostname>
curl -sI https://<hostname>/ | head -1       # the same answer as before
```

For the first few seconds, until the certificate arrives, new connections to
that hostname can fail. Keep anything that takes payments or webhooks for
last, at a quiet hour. Wait a few minutes between hostnames and watch
`docktrine alerts`.

**Way back:** `docktrine routes move <hostname> npm`, effective from the next
connection. If one fails, follow
[A hostname returns 502 or a certificate error](routes.md#a-hostname-returns-502-or-a-certificate-error).

### Send new deploys to the load balancer

Once every app's hostname has moved and had a day of traffic:

```sh
api -X PATCH $A/lb/settings -d '{"router":"lb"}' | jq .router
```

**Check:** deploy an app; its page doesn't say "Routes pending".

**Way back:** the same with `"npm"`.

### Retire NPM

Only when the Migrate screen shows **load balancer** for every hostname you
still want: one that's still on NPM gets a 404 page after this.

```sh
api -X PATCH $A/lb/settings -d '{"npm_http":"","npm_https":""}' | jq '{router, npm_https}'
cd <NPM's compose directory> && docker compose stop      # keep its volumes for a while
```

Take `DOCKTRINE_NPM_URL`, `DOCKTRINE_NPM_EMAIL` and `DOCKTRINE_NPM_PASSWORD`
out of `/opt/docktrine/.env`, then run `docker compose up -d` there.

**Way back:** start NPM again, put those lines back, and set `npm_http` and
`npm_https` again.

Optional, now that NPM is out of the path: **HTTP/3**, with
`api -X PATCH $A/lb/settings -d '{"http3":true}'` and UDP 443 open.

## 3B. From a proxy of your own

The load balancer can pass unknown hostnames to any proxy that serves both
HTTP and HTTPS, not just NPM. The settings are called `npm_http` and
`npm_https` all the same. Docktrine can't import another proxy's
configuration, so routes come from redeploying apps and from
`docktrine routes add`.

1. Read [Look first](#look-first): access rules by address and
   container-name destinations apply to any proxy.
2. Move your proxy to `127.0.0.1:8080` and `127.0.0.1:8443`, and straight
   after it set `npm_http` and `npm_https`, as in
   [Put NPM behind the load balancer](#put-npm-behind-the-load-balancer).
   Every site still answers, through your proxy.
3. `api -X PATCH $A/lb/settings -d '{"router":"lb"}'`
4. Deploy each app again, one at a time. The deploy puts its `hostnames:` on
   the load balancer; check each as in step 3A. An app you haven't deployed
   stays on your proxy.
5. For everything else, `docktrine routes add --host <hostname> --backend
   <host:port>`.
6. Once nothing is left on your proxy, clear `npm_http` and `npm_https` and
   stop it.

A proxy that gets its own certificates over TLS-ALPN or HTTP keeps renewing
them for the hostnames it still serves.

**Way back:** as in 3A, with your proxy's old ports. `routes move ... npm`
only works for hostnames NPM had, so a single app can't go back by itself.

## 3C. Nothing on 80 and 443

```sh
ss -ltnp | grep -E ':(80|443)\b'          # must print nothing
api -X PATCH $A/lb/settings -d '{"acme_email":"you@example.com","router":"lb"}' | jq .router
docktrine lb status                       # live, in sync
```

**Then deploy each app that has `hostnames:` again.** Hostnames get their
routes from a deploy, so one that was deployed before this has none yet.

**Way back:** `{"router":"npm"}` stops the load balancer.

## 4. Move nodes to the private network

Worth it when nodes are behind NAT, change address, or are reached through
SSH tunnels. [The private network](network.md) explains how it works.

1. Give the gateway a DNS name such as `wg.example.com`: a plain A record,
   not behind a proxy such as Cloudflare's.
2. On the gateway and every node, check that `ip route | grep '^10\.88\.'`
   prints nothing. If it doesn't, choose another range with `--cidr`.
3. Open UDP 51820 on the gateway, in its own firewall and any in front of it,
   then:

   ```sh
   docktrine network enable --endpoint wg.example.com
   docktrine network status              # after 30 seconds: gateway and docktrine up
   ```

4. [Back up the gateway's key](network.md#backing-up-the-gateways-key). It
   isn't in `data/`, and losing it cuts every node off.
5. Move one node at a time, a day apart if you can:

   ```sh
   docktrine network join <node>
   docktrine network status              # the node is up
   curl -sI https://<a hostname on it>/ | head -1
   ```

   It checks SSH, Docker and the ingress over the network before switching,
   and undoes everything if one fails. A node whose ingress listens on
   `127.0.0.1` only (the end of an SSH tunnel) has its ingress restarted,
   which takes its apps down for a second or two.

The gateway's own machine can't join as a node: it's the network's hub.

**Way back:** `docktrine network leave <node>`, and `docktrine network
disable` once no node is on it. Keep each node's public SSH and tunnel open
until you're sure: `leave` needs the old address to answer.
[Once a node has run on it for a while](network.md#once-a-node-has-run-on-it-for-a-while)
says what you can close after that.

## 5. Move published ports to the gateway

A port an app publishes on a node can become a route on the gateway, with its
firewall, allow lists and TLS. Follow
[Moving a published port to the gateway](routes.md#moving-a-published-port-to-the-gateway),
one port at a time: each move restarts the container that publishes it.

To see what's published, on the gateway and each node:

```sh
docker ps --format '{{.Names}}\t{{.Ports}}' | grep -- '->'
```

A port that only other containers use needs no route: stop publishing it.

## 6. Run an app on several nodes

This needs the load balancer as the router (step 3 finished), and two nodes on
the private network besides the gateway. Only an app that keeps no data on its
node qualifies: [Replicas](manifest.md#replicas) has the rules, including
what Docktrine can't see, such as sessions in memory and scheduled jobs.

```sh
docktrine scale <env> 2 --app <app> --dry-run     # where they'd go, or why it can't
docktrine scale <env> 2 --app <app>
docktrine status --all                            # 2/2
```

Then put `replicas: 2` in `docktrine.yaml`, or the next deploy goes back to
one.

**Way back:** `docktrine scale <env> 1 --app <app>`.

## Moving off private routes

A [private route](routes.md#private-routes) (`options: { private: true }`)
lets every node in, and its clients use the gateway's address,
`10.88.0.1:5432`. [Private services](manifest.md#private-services) open only
to the apps that declare them, by name (`prod.db.internal:5432`), and
isolation (`docktrine nodes isolation`, in [the CLI](cli.md)) then closes
what apps on one node could reach of each other. Private routes keep
working until you drop them, so this can be done one app at a time.

The order below was rehearsed with requests running: a gateway and three
nodes upgraded from v0.4.5, Postgres on one node and an OpenTelemetry
collector on another, each on an old private route, and a client with a
replica on two nodes, one of them Postgres's. From outside, 40 requests a
second to the client, each one a round trip to Postgres and an OTLP export.

| Step | What restarts | Measured |
| --- | --- | --- |
| 1. Upgrade the gateway | the load balancer | 0.5 s refused (21 requests) |
| 2. Each node's agent | the agent only | nothing lost |
| 3. `private:` on each provider | the provider, stopped first | Postgres 1.1 s (48 requests), the collector 0.2 s (12) |
| 4. `uses:` and the names on each consumer | its replicas, one at a time | nothing lost (in two deploys) |
| 5. Drop the providers' routes | the provider, stopped first | Postgres 1.2 s, the collector 0.3 s |
| 6. Isolation on, node by node | nothing | nothing lost, 0.2 s a node |

A provider with one replica is down for a second or so each time its
`docktrine.yaml` changes, since its new container takes the old one's port on
the node. Its clients see what they'd see on any deploy of it. Their
connection pools are cut too.

### 1. Upgrade the gateway

[Step 1](#1-upgrade), as for any release.

### 2. Upgrade each node's agent

Docktrine brings each node's `docktrine-wg` to the gateway's version the
next time it pushes the node its config: the first deploy with `private:`
pushes to every node. The agent's container is swapped; its key is in its
volume and `wg0` is the host's, so the tunnel stays up and the node stays
the same member. Docktrine's log says `now runs ghcr.io/zeptile/docktrine-wg:…`
for each one.

On a node running WireGuard in userspace (wireguard-go, when the kernel has
no WireGuard), `wg0` lives in the agent's container, so the swap takes the
tunnel down for a few seconds: the node's Docker starts the new agent, kills
the old one and keeps it as `docktrine-wg-old` until the node answers again.

A node that can't pull the image keeps its old agent, with `stays on its
docktrine-wg` and the reason in Docktrine's log. An old agent refuses the
new rules: a deploy with `private:` fails on that node with
`docktrine-wg apply: config: json: unknown field "…"`. Upgrade it by
hand, on the node, with the gateway's version:

```sh
V=v0.5.0    # docktrine version on the gateway
docker pull ghcr.io/zeptile/docktrine-wg:$V
docker rm -f docktrine-wg && docker run -d --name docktrine-wg --network host \
  --cap-drop ALL --cap-add NET_ADMIN --cap-add NET_RAW \
  --security-opt no-new-privileges --read-only --tmpfs /run:mode=755,size=1m \
  --restart unless-stopped --label docktrine.role=wg \
  --log-driver json-file --log-opt max-size=10m --log-opt max-file=3 \
  -v docktrine-wg-data:/var/lib/docktrine-wg ghcr.io/zeptile/docktrine-wg:$V
```

Add `--device /dev/net/tun` if the node has no kernel WireGuard. The key is
in the volume, so the node stays the same member, and the tunnel and the
apps' traffic carried on through it on the bed.

**Check:** `docker logs docktrine-wg 2>&1 | grep docktrine-wg | tail -1`
names the new version, and `docktrine network status` shows the node up.

### 3. Each provider: `private:` beside its route

Keep the `routes:` entry, which its clients still use, and add the port to
`private:` with the apps allowed in:

```yaml
app: db
environments:
  prod:
    routes:
      - port: 5432
        options: { private: true }      # until step 5
    private:
      - port: 5432
        allow: [client/prod, client/preview]
```

```sh
docktrine deploy prod
docktrine links prod      # nothing yet: no app uses it
```

### 4. Each consumer: `uses:` and the names

In one deploy: `uses:`, and the names in place of the old addresses,
`prod.db.internal` here:

```yaml
app: client
environments:
  prod:
    uses: [db/prod, otel/prod]
    env:
      DATABASE_HOST: prod.db.internal    # was the route's address
```

```sh
docktrine deploy prod
docktrine links            # client/prod -> db/prod and otel/prod: allowed
```

The client's nodes let it in before its new containers start, and its
replicas still on the old spec keep what they had until the deploy is over.
The rehearsal measured nothing lost in two deploys (`uses:` alone first,
then the names), from before Docktrine opened the links that early; that
order still works if you'd rather keep each step small.

A pending link (the provider hasn't allowed it) deploys with a warning and
can't connect: `docktrine links approve prod client/prod` in the provider's
repository, or add it to `allow:`.

### 5. Each provider: drop the route

Remove the `routes:` entry and deploy. It can wait for the provider's next
deploy, once nothing uses the route: `docktrine nodes isolation <node>`
lists who still talks through it. Then take its port out of
`docktrine routes app-ports` if nothing else needs it.

### 6. Isolation, node by node

```sh
docktrine nodes isolation <node>           # who talks outside declared links
docktrine nodes isolation <node> on
```

The report samples for 10 seconds (`--seconds`, up to 60): run it while the
apps work, since an idle pooled connection sends nothing. Deploy again what it
lists under "Deploy again before turning isolation on": environments
deployed before the upgrade have no network of their own. Each node took 0.2 s, with no restart and
no failed request.

### Way back

- **A consumer:** `docktrine rollback` to a deployment from before `uses:`
  takes it back to `10.88.0.1`, which works only while the provider still
  has its route and the consumer's nodes aren't isolated. Otherwise every
  request that needs the provider fails: on the bed, 78 seconds until it was
  deployed forward again. In that order: `docktrine nodes isolation <node>
  off` for its nodes, the route back on the provider, then the consumer.
  Done that way, nothing failed.
- **Isolation:** `docktrine nodes isolation <node> off`. Containers come
  back on the shared network with a new address there, with no restart
  and no failed request.
- **A provider:** remove `private:` and deploy. Consumers that still list it
  get a pending link.

## Going back to an older release

A release from before the load balancer doesn't know about its containers, so
it would leave them running, holding 80 and 443. Undo what you turned on
first, in this order, while still on the new release:

1. `docktrine scale <env> 1` for every environment with replicas.
2. Publish TCP and UDP ports on their nodes again, and delete their routes.
3. `docktrine network leave <node>` for every node, then
   `docktrine network disable`.
4. Step 3's way back, so your old proxy has 80 and 443. Without one, set
   `{"router":"npm"}`.
5. `docker rm -fv docktrine-lb docktrine-wg`
6. [Restore the backup](../deploy/README.md#upgrades-and-backups) from before
   the upgrade. Whatever changed in Docktrine since then is lost: apps
   deployed since keep running, but it won't know about those deploys.

## If something goes wrong

| What | Do |
| --- | --- |
| Turning it on answers `409` about missing mounts | [Step 2](#2-add-the-mounts) |
| Every hostname stopped answering after step 3 | The host's firewall ([step 2](#2-add-the-mounts)), then `docktrine lb status`. If it isn't clear at once, take step 3's way back and look afterwards. |
| One hostname answers 502 | Its backend: `docker logs docktrine-lb 2>&1 \| grep <hostname> \| tail`. Often a container's name the host can't resolve. |
| No certificate | DNS doesn't point at the gateway, or port 80 is closed in front of it. `docktrine alerts` says which hostname. |
| A route change broke several | `docktrine lb history`, then `docktrine lb revert <version>`, and `docktrine lb resume` after the fix |
| Docktrine's UI is unreachable | The SSH tunnel above; `docktrine lb safe-mode` as root on the gateway loads only Docktrine's own routes |
| A node won't join the network | It undid itself, and the error says which check failed. "no handshake" means UDP 51820 doesn't reach the gateway. |

## Known limits

- A hostname you drop from `docktrine.yaml` while NPM is still behind the load
  balancer, after new deploys go to the load balancer, falls back to its old
  proxy host in NPM. Delete that one in NPM.
- Loading a new configuration closes open WebSockets and can cut a connection
  that's just being made.
- There's one load balancer, on the gateway: if the gateway is down, so are
  your hostnames. More than one is a
  [future improvement](roadmap/load-balancer.md#future-improvements).
