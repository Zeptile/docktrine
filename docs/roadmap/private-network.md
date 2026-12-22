# Private services and dial-in

**Status:** built · **Depends on:** [load balancer](load-balancer.md) and
its WireGuard network · **Using it:** [the private network](../network.md),
[private services](../manifest.md#private-services), [moving off private
routes](../migrating.md#moving-off-private-routes)

Apps say in `docktrine.yaml` which other apps they talk to, and Docktrine
gives them a stable name for each and enforces the rest. People join the
same network from their laptop or phone and reach the private services
their access allows.

## Why

- A database or collector used by apps on other nodes needs a
  [private route](../routes.md#private-routes) today: an admin allows a
  gateway port, clients hard-code `10.88.0.1:5432`, and two databases can't
  both use 5432.
- A private route is open to the whole network. What may use it is a
  matter of nodes, not of apps.
- Nobody can reach a private service from their own machine without a
  shell on a node.

## In docktrine.yaml

```yaml
app: shop-db
environments:
  prod:
    private:
      - port: 5432                 # what clients connect to
        service: db                # compose apps; default: expose.service
        target: 5432               # the container's port; default: port
        protocol: tcp              # default; or udp
        allow: [shop/prod, shop/preview]
```

```yaml
app: shop
environments:
  prod:
    uses: [shop-db/prod]           # reached at prod.shop-db.internal:5432
```

- **Both sides must agree.** `uses` without a matching `allow` is a
  *pending* link: the consumer deploys, with a warning, and can't connect
  until it's allowed.
- **`allow` entries** are `app/environment`; `shop/preview` covers every
  preview of `shop`, and `shop/*` all its environments. They are read from
  the last successful deploy of the provider.
- **`uses` entries** name one environment each, not a preview, since
  previews can't have `private:`. An app may use another of its own
  environments (`shop/preview` using `shop/staging`), but not the same one.
- **Live grants.** Someone who may deploy the provider can approve or
  revoke a link from the UI, CLI or MCP, with no deploy. A grant is kept
  apart from the file and shown as such. A revocation wins over `allow`
  until it's lifted. Every change is in the audit log.
- **What a grant covers.** Like an `allow` entry, one environment,
  `shop/preview` or `shop/*`, and every port of the provider; `allow` is by
  port. Any revocation that covers a consumer also wins over a more precise
  grant.
- **When one side is destroyed.** Destroying the provider drops its grants
  and revocations. Destroying the consumer drops its grants (`shop/preview`
  and `shop/*` go with the app's last environment), but not its
  revocations: deploying it again would undo them.
- Private hostnames: `http: { private: true }` ([below](#private-hostnames)).

## Names and addresses

An environment with `private:` gets one address on the network, for as long
as it exists, and the name `<environment>.<app>.internal`. Dotted, because
`shop-prod`/`db` and `shop`/`prod-db` would otherwise share a name.
`.internal` is reserved for private use.

- Nodes take addresses from the bottom of the range, services and devices
  from the top down. The same table remembers released ones.
- No interface holds a service's address. The gateway's agent redirects it
  (NAT) to a port of the service's own, 20000 to 24999, that the load
  balancer listens on. Each service has its natural port, even one
  something else on the gateway uses; replicas and failover work, and the
  gateway's app ports aren't involved.
- The load balancer doesn't bind the addresses: after a reboot, before
  `wg0` is up, it would refuse its whole config, public sites included
  ([results](#what-the-test-bed-showed)).
- Containers get the names of what they use as host entries
  (`ExtraHosts`), pending links included. The address never changes, so
  nothing needs updating, except for a provider that had no address when
  the consumer deployed: the deploy log says to deploy it again.
- Devices resolve them through the [network's DNS](#names-on-devices).

## How rules are enforced

A container's packets leave its node with the node's address, so the
gateway can't tell two apps on one node apart. Two layers:

1. **On the consumer's node**, the agent matches the bridge a packet comes
   from (`-i <bridge>`: a container can't fake that) with the service's
   address and port. Only the bridges of allowed environments pass. Every
   other packet a container sends to the network's range is dropped, except
   to the gateway's own address (private routes): a service made later is
   closed on a node that hasn't heard of it.
2. **On the gateway**, the agent lets a service's port in only from nodes
   running an allowed consumer, and from allowed devices. WireGuard ties
   each source address to a key. Containers on the gateway itself are
   matched by bridge, in `INPUT`.
3. **Around the back**: the port a service publishes on its node's private
   address is open to the gateway alone. The provider's node refuses its
   own containers there, and the gateway refuses its containers, which
   leave with the gateway's address and would pass for the load balancer.

The [exact rules](#the-rules) are below.

This needs a network per environment, instead of the one all apps on a
node share: `docktrine-<app>-<environment>`, made by Docktrine from a pool
of small subnets (Docker's default pool runs out at about 30 networks). The
node's ingress joins each one, to route its hostnames.

- **Subnets** are /26 (61 containers) from `10.89.0.0/16`. Docker refuses
  one that overlaps another of its networks, but makes one over a route of
  the host's without a word: Docktrine checks the node's routes and skips
  what's taken.
- **A container on two networks** leaves by one of them, by default the
  first by name: `docktrine`, the shared one, where no rule can tell it
  apart. Its own network needs a higher `GwPriority` (Docker 28 or later;
  an older node can't be a consumer with isolation off).
- **In a stack,** every service joins it, with the higher priority, except
  those on another's namespace (`network_mode`); the exposed one is still on
  the shared network too.

Revoking a link also cuts its open connections: the rules come before any
that accepts established connections, so no conntrack tool is needed. A
node that's offline keeps its last rules; the gateway's side applies at
once.

**On the same node**, the agent sends a service's address straight to the
container instead of through the gateway: no detour, and it keeps working
with the gateway down. The rule names the container's address, so it
follows deploys and restarts. Docktrine tells the node which of its
consumers' services have a replica there, by the replica's node port; the
agent, which has no Docker socket, finds the container in Docker's own
DNAT rule for that port, at every apply and every 2 seconds in between.
With none (the container is down, or Docker's nftables backend), the
consumers go through the gateway like any other node's. A filter chain
lets only allowed bridges on and drops the rest, so a revocation cuts
these connections too.

**Not covered:** containers with the host's network, or deployed with host
access. They count as the node itself, which may not open services
(refused in `OUTPUT`, since the gateway can't tell it from its
containers), but may open its own containers' published ports. And
while isolation is off, apps on the provider's own node: they share the
network `docktrine` with it and reach its container directly, where no rule
applies.

### Turning isolation on

Private services enforce their rules from the first day, except between
apps that share a node's `docktrine` network. Closing that, and what apps
could already do is a switch per node, off on upgrade and on for nodes
added later:

- **Off:** environments have their own network and are still on the shared
  one too.
- **Report:** which apps talk to each other over the shared network or
  through old private routes, from sampling the containers' connections,
  with the `private:`/`uses:` lines that would replace it; and which
  environments must be redeployed first.
- **On:** containers leave the shared network, with no restart, and only
  declared links pass. Turning it off puts them back.

Private routes (`options: { private: true }`) keep working for custom
routes and nodes with isolation off.

How it's built (step 10):

- **Sampling.** Docker doesn't load `br_netfilter`, so traffic between two
  containers of one bridge never reaches iptables or conntrack. The agent
  (`docktrine-wg sample`) adds a table of the `bridge` family for the
  sample's length (10 s by default), recording each tcp and udp packet
  entering a bridge (`prerouting`) or sent into one by the host (`output`:
  the gateway's replies), resets left out, then removes it. A tcp
  connection counts once seen both ways, so refused ones don't; the server
  is the side with the non-ephemeral port. Docktrine maps the addresses to
  containers (by their labels) and the gateway's address and port to apps'
  old private routes. Talks over a declared link use the service's address
  and aren't listed. An idle pooled connection sends nothing in a sample
  and is missed: sample longer, or while the app works.
- **The switch** is `servers.isolated`. On, Docktrine disconnects every app
  container that has its environment's network from `docktrine` (no
  restart: the container already leaves by its own network); off, it
  connects again those a deploy puts there, marked
  `docktrine.shared-network` (an image app, a stack's exposed service,
  with its service name as alias), at gateway priority -1, so that one
  deployed while isolated, whose own network has priority 0, still leaves
  by it (step 18). They come back with a new address on the shared
  network: names keep working, addresses don't. Containers
  without their own network stay, and are listed to redeploy. Deploys on
  an isolated node leave the shared network out.
- **Old private routes:** an isolated node's agent drops its containers'
  connections to the gateway's address on the ports of apps' old private
  routes (`DOCKTRINE-WG-ISOLATE` in `DOCKER-USER`, `-o wg0`). Custom
  routes stay open.

## Devices

A device is a member of the network that belongs to a user. It uses the
standard WireGuard apps.

- **Keys:** the browser or the CLI makes the key pair and builds the config
  file or QR code. Docktrine gets the public key only. The config is shown
  once.
- **Expiry:** 90 days by default, a network setting, which can be off.
  Expired, the gateway drops the peer; renewing in Docktrine brings the same
  config back. The owner is warned 7 days before.
- **Access:** a new permission, **Connect** (`apps.connect`), scoped like
  the others to apps and environments. Deployers and admins have it. A
  device reaches the private services and hostnames of the environments its
  owner has it on. Changes to roles, teams or the user apply within
  seconds; suspending a user drops their devices until they're
  reinstated.
- **Nothing else:** not nodes, not Docktrine's own port, not other devices.
  Only the private range goes through the tunnel (split tunnel).
- Everyone manages their own devices. `network.manage` sees and removes all.

How it's built (step 12):

- A device is a member of kind `device` (intermittent, so it never raises
  a member alert) with a `network_devices` row; removing either removes
  both, and so does removing the user. Its address comes from the top of
  the range, like services'. Names: 15 characters at most, since wg-quick
  names the interface after the config file.
- On the gateway, `DOCKTRINE-WG-DEVICES` in the **raw** table's
  `PREROUTING` (`-i wg0`) drops every packet from a device's address. In
  the filter table, `DOCKTRINE-LB-INPUT` and the services' chains accept
  before ours could drop, in whatever order the jumps were made. Rules that
  let a device through (steps 13 and 14) go above its `DROP` there.
- Expiry: the loop marks a device past its date `expired` before it renders
  the gateway's config, so the peer goes within one pass (30 s). The
  warning is a `network-device` alert (warning, subject `owner/device`)
  that the owner and `network.manage` see, opened 7 days before and kept
  while it's expired; `devices list` says so too.

How it's built (step 13):

- The gateway's loop works out, at every render, which environments with
  `private:` each device's owner has `apps.connect` on (the environment's
  node, app and name, as for any permission). Each port of those services
  gets a `RETURN` for the device above its `DROP` in the raw table, and
  the device joins the service's `Members` for the filter's `ACCEPT`. The
  raw table sees every packet, so a port that goes cuts what was open.
- A change of users, teams, roles or grants wakes the loop (the API's
  `manageAccess` routes, once they succeed); deploys and destroys already
  push. On the bed a held connection stopped within 0.2 s of the change.
- **Suspending** a user takes their devices' peers off the gateway, but
  keeps the devices: reinstated, the same configs work again. Removing
  the user removes them (step 12). (Was: "disabling a user drops their
  devices", which didn't say whether for good.)

How it's built (step 16):

- "My devices" (`#/devices`, from the account menu) for everyone; the
  Network page lists everyone's, with the expiry setting, for
  `network.manage`. The browser makes the key pair: WebCrypto's X25519
  where the page is a secure context, else a small X25519 of its own, since
  Docktrine is often opened over plain HTTP by address, where
  `crypto.subtle` is missing. The config (`web/src/lib/wireguard.ts`, the
  same text as the CLI's) and its QR code live in the drawer until it
  closes.

### Names on devices

The gateway's agent answers DNS on its private address, to devices alone.
It knows `.internal` names and private hostnames, and only answers those the
device may reach. The WireGuard apps send every lookup to a tunnel's DNS
server, so others are passed on to the gateway's own resolver. A config can
be made without DNS, for people who would rather use addresses.

How it's built (step 14):

- The agent's daemon answers on the gateway's address, port 53, udp and
  tcp, only with devices among the peers (the config's `dns`; none, and
  configs render as before). Each device's packets to it get a `RETURN`
  in the raw table and an `ACCEPT` first in `DOCKTRINE-WG-INPUT`: an
  accept, since the server is ours and ufw would drop it. With firewalld,
  53 opens in `wg0`'s zone, as private ports do.
- A name a device may see is answered (A, TTL 30 s; other types empty);
  any other name under `.internal` is `NXDOMAIN` and never passed on. The
  rest goes to the nameservers of the gateway's `/etc/resolv.conf` (2 s
  each, at most 3), over the device's protocol; none answers: `SERVFAIL`.
- Anyone not a device of the config (nodes, a packet that reached the
  address from outside the tunnel) gets no answer at all, whatever the
  firewall let through.
- Port 53 taken on that address (or on 0.0.0.0, by a program without
  `SO_REUSEADDR`): the daemon tries again every 5 s, `docktrine-wg status`
  says why, and Docktrine raises a `network-dns` warning. Devices still
  reach services by address.
- Configs carry `DNS = <gateway address>`; `devices add --no-dns` leaves
  it out.

### docktrine connect

For a machine without WireGuard or root:

```sh
docktrine connect shop-db/prod              # 127.0.0.1:5432
docktrine connect shop-db/prod --port 15432
```

WireGuard runs inside the CLI (wireguard-go with netstack, as in
Docktrine itself) as a temporary device, removed when the command ends or
stops renewing.

How it's built (step 17):

- `GET /network/services` lists the private services of the environments
  the caller has `apps.connect` on: what their devices reach, and what
  `connect` picks from (a numbered list without arguments, or
  `app/env`, `app` alone, the `.internal` name, each with `:port`). Each
  port opens on `127.0.0.1` at its own number; `--port`, once per port in
  the order listed, moves them. Ports are taken before the device is
  added, so a busy one fails with nothing left behind. TCP and UDP.
- A temporary device is `connect-<6 hex>`, with a **2-minute lease**
  instead of the network's expiry (also when expiry is off). The CLI
  renews it every 30 s, unaudited; adding and removing it are audited.
  The hub's loop **removes** a temporary device whose lease is up rather
  than marking it expired, so a killed CLI leaves nothing after at most
  2.5 minutes.
- Ctrl-C, SIGTERM or SIGHUP remove it at once. A renewal answered 404
  (the machine slept past its lease, or someone removed it) makes a new
  device with a new key, and new connections use it. No handshake for
  3 minutes: the gateway's name is looked up again and the CLI says it's
  reconnecting.

### Private hostnames

`http: { private: true }` closes an environment's hostnames to the internet.
They keep their public name and certificate:

- The load balancer answers them only to devices whose owner may connect,
  by a matcher of ours fed through the admin API, so a change of access
  isn't a config change. Everyone else gets what an unknown hostname gets.
- The network's DNS gives devices the gateway's private address for them.
- Certificates come over HTTP-01 by default, which needs the public DNS
  record to stay. With a DNS provider set (Cloudflare), they come over
  DNS-01 instead, which Docktrine only uses for wildcards today. The
  hostname then needs no public address record, and the DNS check doesn't
  ask for one. Either way the name appears in public certificate logs,
  unless a wildcard certificate covers it.
- Not on hostnames still behind NPM.

How it's built (step 15):

- The environment's generated route gets `options.private` (only that
  route may have it on HTTP). Each of its Caddy routes matches
  `docktrine_private: {route: <id>}` beside the host: the module's
  matcher checks the connection's own address (never a header) against
  the list `PUT /docktrine/private/<route>` set. No list: no one. Lists
  are kept in `private.json` beside `upstreams.json`, so a Caddy
  restarted while Docktrine is down lets the same devices in (tested).
- Outsiders fall through to whatever comes next, as for a name with no
  route. On port 80 a route of its own answers them like an unknown name,
  since Caddy's redirect to HTTPS would show the name is served.
- The load balancer's loop syncs the lists at each reconcile, by hash,
  from the hub's `PrivateHostAccess` (devices by environment, from
  `apps.connect`); the hub wakes it when that changes, so a grant applied
  in 0.3 s and a revocation in 2.5 s on the bed, with no config load.
- The gateway's raw table lets those devices in to its own address on
  80, 443 and 443/udp, above their `DROP`; the filter already lets the
  tunnel in to those ports for nodes. A device let in for one private
  hostname still gets "No app here" for the others: the matcher decides.
- The network's DNS answers the exact names (not wildcards) with the
  gateway's address, to those devices only; others get the public answer.
- With a DNS provider, the names go in the DNS-01 policy, and the DNS
  check calls a name without a record fine ("no public record needed").
- A deploy is refused while one of the hostnames is behind NPM, and so is
  moving a private hostname back to NPM: NPM would serve it to everyone.

## Storage

- `private_services` and `private_service_ports`: an environment's address,
  and each port with its port on the gateway. The node's port differs by
  replica, so it's with the replica, as for public routes.
- `app_links`: only the live grants and revocations: consumer, provider, who
  and when. What the files say is read from the current deployments, so it
  can't differ from what runs.
- `network_devices`: member, owner, name, expiry, temporary or not.
- `servers.isolated`: the switch.

## Not in this milestone

- Docktrine's own UI, or nodes' SSH, on the network only.
- Reaching machines behind a node (a home LAN), or sending a device's
  internet traffic through the gateway.
- Rules by method or path, or encryption between apps beyond the tunnel.
- More than one gateway.
- Handing a consumer its connection string: that's
  [managed databases](managed-databases.md).

## Known gaps

Found while building it, left for later:

- **Nodes' agents aren't upgraded with the gateway.** An older
  `docktrine-wg` refuses the new config (`unknown field`), and deploys with
  `private:` on that node fail until it's upgraded by hand
  ([migrating](../migrating.md#2-upgrade-each-nodes-agent)). A hub-driven
  agent upgrade, or at least an error that says so, would fix it.
- **A consumer's new `uses:` reaches the firewall at the end of its
  deploy**, since links come from the current deployment: replicas already
  calling the name fail until then (up to 20 s on the bed). The guide says
  to add `uses:` first and the names in a second deploy; syncing the
  deploying spec's links before replicas take traffic would fix it.
- `docktrine connect` dials addresses, not the network's DNS, and its first
  handshake takes about 5 s (the gateway gets the peer just after
  wireguard-go's first try). No MCP tool lists `GET /network/services`.
- Devices have no MCP tools (list, add, renew, remove): only the API, the
  CLI and the UI.
- UDP through `docktrine connect` is tested against an in-process peer
  only, not a service on the bed. Isolation reports were only run after
  the rehearsal's move, when they were empty, not before it.
- On phones the Network page's members table scrolls sideways (the device
  list beside it uses cards).

## What the test bed showed

Step 1 of the build, on 2026-12-21: a gateway and two nodes as
`docker:dind` (Docker 29.10.2, iptables-nft), WireGuard and the rules set by
hand, with [`lb/bench/private-network.sh`](../../lb/bench/private-network.sh).
Its full run makes 254 checks, of what must pass and what must be refused;
all hold.

| Question | Result |
| --- | --- |
| Two services and a public route on one port, each binding its address | Works, tcp and udp: the most specific listener wins |
| The same after a reboot, before `wg0` has the addresses | **Fails.** Caddy refuses the whole config (`cannot assign requested address`) and restarts in a loop: public sites are down until the agent is up |
| The same with the port published by a container on the gateway | **Fails.** Caddy can't bind it, and Docker's DNAT, which matches any local address, sends the service's clients to that container |
| NAT to a port each, nothing on `wg0` | Works for all of these. After a reboot the sites are up at once, the services when the agent has put its rules back |
| Bridge rules in `DOCKER-USER`: no firewall, ufw, firewalld | The same rules work on all three, with nothing opened in ufw or firewalld, and survive `ufw reload`, `firewall-cmd --reload` and a restart of dockerd |
| Docker's nftables backend (opt-in in 29) | There's no `DOCKER-USER`. The same chain works when jumped to from `FORWARD` |
| Getting around them through published ports | Possible without the third layer above, from the provider's node and from the gateway; refused with it |
| Revoking with a connection open | Cut at once, by either side alone |
| Docker's default pool | Ends at 30 networks |
| An ingress on 60 networks | 50 ms to join each, and a kept-alive connection through it never broke. Restarted, all 60 apps answer in 6 s; made again with its networks from the start, in 3 s. 23 MiB, 464 iptables rules on the node |

Binding with `net.ipv4.ip_nonlocal_bind=1` also gets the sites through a
reboot, but it's a setting for the whole host that is itself gone until the
agent runs, and doesn't help with ports in use.

One-byte round trips on an open connection, all machines on one Apple M1
Max, so the network between them costs nothing:

| Path | p50 | p99 | New connection, p50 |
| --- | --- | --- | --- |
| Container to container, one bridge | 8 µs | 18 µs | 0.16 ms |
| Service on the same node, straight to the container | 11 µs | 20 µs | 0.09 ms |
| Service on the same node, through the gateway | 0.43 ms | 2.4 ms | 1.0 ms |
| Service on another node | 0.48 ms | 2.6 ms | 1.0 ms |
| A private route today | 0.53 ms | 2.7 ms | 1.0 ms |

The gateway costs about half a millisecond, plus two real network round
trips (consumer to gateway, gateway to provider).

Step 9, the same with the agent's rules and a real Docktrine
(`lb/bench/failover.sh up`), Python's echo server and probe of
`private-network.py`:

| Path | p50 | p99 | New connection, p50 |
| --- | --- | --- | --- |
| Same node, through the gateway (before) | 384 µs | 4.6 ms | 1.06 ms |
| Same node, straight to the container (after) | 12 µs | 44 to 138 µs | 0.10 to 0.11 ms |
| Another node, through the gateway | 407 µs | 4.9 ms | 1.05 ms |

### The rules

For `shop-db` at `10.88.255.254:5432` with the gateway port 20001, its
provider's node `10.88.0.17` publishing 15432, and the consumer `shop` on
the node `10.88.0.16`. udp is the same. Chain names are the agent's to
choose; every jump goes first in its parent.

```sh
# The gateway
iptables -t nat -A PREROUTING -d 10.88.0.0/16 -j SVC-NAT       # before Docker's
iptables -t nat -A SVC-NAT -d 10.88.255.254 -p tcp --dport 5432 -j REDIRECT --to-ports 20001
iptables -A INPUT -p tcp --dport 20000:24999 -j SVC-IN
iptables -A SVC-IN -i wg0 -s 10.88.0.16 -p tcp --dport 20001 -m conntrack --ctstate DNAT -j ACCEPT
iptables -A SVC-IN -i <shop's bridge> -p tcp --dport 20001 -m conntrack --ctstate DNAT -j ACCEPT
iptables -A SVC-IN -j DROP                                     # also from the internet
iptables -A DOCKER-USER ! -i wg0 -d 10.88.0.17 -p tcp --dport 15432 -j DROP

# The consumer's node
iptables -A DOCKER-USER ! -i wg0 -d 10.88.0.0/16 -j SVC-FWD
iptables -A SVC-FWD -i <shop's bridge> -d 10.88.255.254 -p tcp --dport 5432 -j RETURN
iptables -A SVC-FWD -d 10.88.0.1 -j RETURN                     # private routes
iptables -A SVC-FWD -j DROP

# The provider's node, in DOCKER-USER and in INPUT (docker-proxy)
iptables -A DOCKER-USER -p tcp -m conntrack --ctdir ORIGINAL --ctorigdst 10.88.0.17 --ctorigdstport 15432 -j SVC-PUB
iptables -A SVC-PUB -i wg0 -s 10.88.0.1 -j RETURN
iptables -A SVC-PUB -j DROP

# Both on one node
iptables -t nat -A PREROUTING -d 10.88.0.0/16 -j SVC-NAT
iptables -t nat -A SVC-NAT -i <shop's bridge> -d 10.88.255.254 -p tcp --dport 5432 -j DNAT --to <container>:5432
iptables -A DOCKER-USER ! -i wg0 -m conntrack --ctdir ORIGINAL --ctorigdst 10.88.255.254 -j SVC-FWD
iptables -A SVC-FWD -i <shop's bridge> -o <provider's bridge> -p tcp -m conntrack --ctorigdst 10.88.255.254 --ctorigdstport 5432 -j ACCEPT
```

`REDIRECT`, not `DNAT` to `10.88.0.1`: with that, udp from containers on
the gateway gets no answer, since the reply leaves from their bridge's
address. On one node `RETURN` works as well as `ACCEPT` as long as Docker
publishes the port, which a service's is.

The agent's version is `internal/wgnet/services.go`, and its golden files
(`gateway-services`, `node-consumer`, `node-provider`) are what
`private-network.sh agent` and `wg/smoke-test.sh` apply; `node-both`, a
consumer beside its provider, was tested with Docktrine itself. It
differs from the above in this:

- The gateway drops the services' ports one by one, not the whole range,
  which a public route or the host may use too; and in ip6tables as well,
  since the load balancer listens on both.
- A port is open only as redirected from its own service's address
  (`--ctorigdst`), so a connection never carries over to a service that
  gets the port later.
- The node's own processes are refused in `OUTPUT`.
- With no `DOCKER-USER`, the jumps are in `FORWARD` until there is one.
- Each chain is replaced in one go, so a change never opens a gap or
  refuses an allowed connection.
- On one node, the nat chain is the agent's own (`DOCKTRINE-WG-SVC-LOCAL`,
  `-d 10.88.0.0/16` from `PREROUTING`), and the filter's is jumped to with
  `--ctstate DNAT --ctorigdst 10.88.0.0/16`, `RETURN`s Docker's own DNAT
  to the node's address, and `RETURN`s the allowed bridges without `-o`:
  only the agent's DNAT sends a service's address anywhere. It is there
  on every node with services, so a revoked link's last DROP still cuts.

A revoked connection gets no more through from the consumer. What the
service had already sent, up to a window of it, can still arrive.
