# Runbook: moving prd1-tor's raw ports onto the gateway

The plan for moving the TCP and UDP ports prd1-tor's apps publish today
(a database, Git over SSH, a game server: whatever the survey finds) onto
Docktrine's load balancer, one port at a time, each with a check and a way
back. The background is in
[TCP and UDP routes (phase 3)](load-balancer.md#tcp-and-udp-routes-phase-3)
and the user guide, [TCP and UDP routes](../routes.md#tcp-and-udp-routes).

It runs in a normal session with the user there, after the
[load balancer migration](lb-migration-prd1-tor.md) (the load balancer
holds 80 and 443) and, for apps on other nodes, the
[WireGuard runbook](wireguard-prd1-tor.md). Nothing here has been run on
prd1-tor yet; it was rehearsed on a local copy (see [Rehearsal](#rehearsal)).

## Rules for the session

- **Phase 0 is read-only.** It lists; it changes nothing. Run it, write
  down what it finds, and agree with the user which ports move, if any.
  Moving none is a fine outcome.
- **One port at a time**, and the user says yes before each. Each move
  restarts the container that publishes the port (a second or two without
  it), so pick a quiet time, and tell whoever uses it.
- **Hands off the apps** otherwise: nothing else is redeployed, restarted
  or edited. `notes/dev` can be redeployed freely.
- **Check before going on.** Every phase has a check; if it fails, take
  that phase's way back first and look afterwards.
- Commands run as root on prd1-tor (`ssh prd1-tor`, then `sudo -i`), with
  the `docktrine` CLI and the `api` helper from the
  [load balancer runbook](lb-migration-prd1-tor.md#before-the-day), unless
  they say "on the node". `<port>`, `<app>`, `<node>` and `vX.Y.Z` are
  placeholders.

## Before the day

1. **A release with phase 3** (TCP and UDP routes), for amd64. Check:

   ```sh
   docker manifest inspect ghcr.io/zeptile/docktrine:vX.Y.Z >/dev/null && echo ok
   docker manifest inspect ghcr.io/zeptile/docktrine-wg:vX.Y.Z >/dev/null && echo ok
   ```

   The gateway runs `docktrine-wg` for the firewall as soon as a TCP or UDP
   route exists, even with the private network off.
2. **The cloud provider's firewall**, if prd1-tor has one: each port that
   moves must be open there (it already is, if clients reach it today).
3. **A way to test each port from outside**: the client the app's users
   have (psql, git, a game client), or `nc -vz prd1-tor <port>` (`-u` for
   UDP) from the laptop.

## Phase 0: survey (read-only)

On prd1-tor:

```sh
docktrine version
docktrine lb status                      # live, router lb, and its Ports table (none yet)
docktrine nodes list                     # the nodes, and which one is prd1-tor itself
docktrine network status                 # which nodes are on the private network
docktrine routes app-ports               # "may not take any gateway port" until set

# What publishes a port on this machine, and who holds each listening port
docker ps --format '{{.Names}}\t{{.Ports}}' | grep -- '->'
ss -Hltnup | grep -v 127.0.0. | awk '{print $1, $5, $7}'

# The firewall in front of them
ufw status verbose 2>/dev/null; firewall-cmd --list-all 2>/dev/null
iptables -S DOCKER-USER 2>/dev/null
```

And on each node (over SSH, read-only too):

```sh
docker ps --format '{{.Names}}\t{{.Ports}}' | grep -- '->'
```

For each published port that isn't 80, 443, 3000 (Docktrine) or the
WireGuard port, write down:

- **The port and protocol**, and the container and app that publish it. A
  Docktrine app's containers are named `<app>-<env>-...`, and `docktrine
  status` lists the environments; anything else was started by hand or by a compose file
  outside Docktrine.
- **Where it runs:** prd1-tor itself, or a node (on the private network or
  not).
- **Who uses it, and from where.** A port only other containers use (a
  database reached by name on a Docker network) doesn't need to be public at
  all: that's a finding of its own, not a move. A port used from one place
  wants an `allow` list.
- **Bound where:** `0.0.0.0` (public, and Docker bypasses ufw for it) or
  `127.0.0.1` (local already; leave it).
- **What kind:** plain TCP, TLS the app ends itself (passthrough), Postgres
  that could get TLS from the gateway (`tls: auto`, `starttls: postgres`),
  or UDP (sessions restart on every load balancer config load: ask whether
  the app minds).
- **Whether it can move:** a port on the gateway can't be 22, 80, 3000,
  2375/2376 or the WireGuard port (TCP), or 443 or the WireGuard port
  (UDP); TCP 443 only with TLS by SNI. A port already in `docktrine lb
  status`'s table is a route's.

Then decide with the user, port by port: move, leave, or stop publishing.

## Phase 1: upgrade Docktrine

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/download/vX.Y.Z/install.sh | bash -s -- --upgrade vX.Y.Z
```

**Check:** nothing changes until a TCP or UDP route exists.

```sh
docktrine version                        # vX.Y.Z on both lines
docktrine lb history | head -3           # no new version: the same config hash as before
docker ps --format '{{.Names}}' | grep docktrine-wg   # nothing, unless the network is on
iptables -S | grep -c DOCKTRINE-LB       # 0
```

**Way back:** the installer's rollback (it printed the backup it took).

## Phase 2: each port, one at a time

Pick the path by where the port is published.

### A. A Docktrine app on a node on the private network

```sh
docktrine routes app-ports <port>        # admins; add to what's there, comma-separated
```

In the app's `docktrine.yaml`, add the route and drop the port from
`publish:` (or the compose file's `ports:`), in the same change:

```yaml
    routes:
      - port: <port>
        service: <service>               # compose apps
        # tls: auto + hostnames + options.starttls: postgres for Postgres
        # options: { allow: [<the clients' CIDRs>] }
```

```sh
docktrine deploy                         # its log names the gateway port it routes
```

The container is recreated, published on the node's private address only;
the gateway's port answers as soon as the deploy is done.

**Way back:** revert the change (the `routes:` entry out, `publish:` back)
and `docktrine deploy`: the route and the gateway's port go with it.
(`docktrine rollback <env>` should do the same; it wasn't rehearsed.)

### B. A port published on prd1-tor itself

A container started by hand, a compose stack outside Docktrine, or a
Docktrine app on prd1-tor added as an SSH node (`routes:` refuses it: the
gateway can't join its own network). It moves to `127.0.0.1` at another
port, behind a custom route. Pick a free local port (`ss -Hltn | grep
:<local>` prints nothing), e.g. `1<port>`:

```sh
docktrine routes add --tcp <port> --to 127.0.0.1:<local> --name <app>-<port> --disabled --dry-run
docktrine routes add --tcp <port> --to 127.0.0.1:<local> --name <app>-<port> --disabled
```

Then republish the container on `127.0.0.1:<local>` and enable the route
straight after, so the gap is about a second:

- a container started by hand: `docker inspect <c>` for its flags first,
  then `docker rm -f <c> && docker run ... -p 127.0.0.1:<local>:<container
  port> ...` (same name, volumes, env, restart policy);
- a compose stack: change `ports:` to `127.0.0.1:<local>:<container
  port>`, then `docker compose up -d <service>`;
- a Docktrine app: `publish: ["127.0.0.1:<local>:<container port>"]`, then
  `docktrine deploy`.

```sh
docktrine routes enable <app>-<port>     # loads it at once
```

Enabling it before the port is free isn't harmful: it shows **Port taken**
(and an `lb-port-taken` alert) and loads at the next check once the port
is free, up to a minute later.

**Way back:** `docktrine routes rm <app>-<port> -y`, then republish the
container as it was (`-p <port>:<container port>`). About a second.

### The check, either way

```sh
docktrine lb status                      # Ports: <proto>/<port> open, the route's name
iptables -S DOCKTRINE-LB-INPUT           # -p <proto> --dport <port> -j ACCEPT (ufw or none)
docktrine routes test tcp://prd1-tor:<port> --connect
docktrine alerts                         # no lb-port-taken or lb-firewall
```

and from the laptop: the real client, or `nc -vz prd1-tor <port>`. For
path B, the old port must no longer answer from outside: `nc -vz prd1-tor
<local>` is refused.

Leave it a day before the next port.

## Afterwards

- **Path A on a node that reboots:** a container bound to the node's
  private address fails to start if Docker starts it before WireGuard is
  up, and Docker doesn't retry. Since phase 4 Docktrine starts it once the
  node is back on the network; check its routes' ports from outside anyway.
- Ports that only other containers use: stop publishing them (a separate
  change to each app, with the user).
- `ufw status` doesn't list the gateway's routes: they're in Docktrine's
  own chain, `DOCKTRINE-LB-INPUT`. The `docktrine lb status` table is the
  list.

## If something goes wrong

| What | Do |
| --- | --- |
| Port taken for more than a minute after the move | `ss -Hltnup \| grep :<port>`: what still holds it. A container left publishing it: remove it. |
| `lb-firewall` alert, or the port open in `lb status` but nothing from outside | `docker logs docktrine-wg` on prd1-tor; then the provider's firewall. Way back meanwhile. |
| The client connects but fails | `docktrine routes test ... --connect`: the backend from Docktrine. For TLS, the certificate the handshake shows. |
| UDP clients drop when a route changes | Expected: UDP sessions restart on every load. Leave that port published if the app can't take it. |
| Docktrine itself down | The load balancer keeps its last config, and the agent its ports: routes keep working. Way back by hand (republish the container on its old port) if needed. |

## Rehearsal

Run on 2026-12-14 on the laptop: a privileged `docker:dind` as prd1-tor
(no ufw, so iptables; network off), images built here with fake tags
(v0.2.98 from `milestone/lb`, before phase 3; v0.2.99 from this branch).
Docktrine was installed with the installer (`--version v0.2.98 --public`),
and `legacy-db` (Postgres 16) published `0.0.0.0:5432` the way a hand-run
container would. A loop on the laptop ran `pg_isready -h <gateway> -p 5432`
every 0.2 s, printing each change.

- **Survey:** every command above ran without changing anything;
  `docker ps` and `ss` showed `legacy-db` on 5432 (docker-proxy) next to
  Docktrine on 3000 and Caddy on 80 and 443.
- **Upgrade** (2.9 s): containers, `iptables-save` and the listening ports
  were identical before and after (apart from the image tags), the
  load balancer ran the same config (`26c24ddce592`, version 1, no new
  load), no `DOCKTRINE-LB-INPUT`, no `docktrine-wg`.
- **Path B, route first** (the order not to use): `routes add` while
  `legacy-db` held 5432 gave `tcp/5432 taken ... bound on 0.0.0.0, ::`, an
  `lb-port-taken` warning, `docktrine-wg` started, and `legacy-db` kept
  answering. Republished on `127.0.0.1:15432`: **no response for 53 s**,
  until the next check loaded the route (version 2).
- **Way back:** `routes rm` and republish on 5432: 1.2 s without it; the
  chain and `docktrine-wg` were gone.
- **Path B, disabled then enabled:** 1.2 s without it (`no response` at
  .837, `accepting connections` at .072 the next second); `lb status`
  `tcp/5432 open legacy-db`, `-A DOCKTRINE-LB-INPUT -p tcp -m tcp --dport
  5432 -j ACCEPT`; psql from the laptop through the gateway answered
  `PostgreSQL 16.16`, and 15432 was refused from outside.
- **Path A** wasn't repeated: step 6 of phase 3 deployed a compose app's
  Postgres and a UDP echo through `routes:` on a node over WireGuard, with
  `publish:` next to it, and reached both from the laptop.
