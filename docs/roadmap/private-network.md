# Private services and dial-in

**Status:** built · **Depends on:** [load balancer](load-balancer.md) and
its WireGuard network · **Using it:** [the private network](../network.md),
[private services](../manifest.md#private-services), [moving off private
routes](../migrating.md#moving-off-private-routes) · **Measured:**
[test bed](../../lb/bench/README.md#private-services)

Apps say in `docktrine.yaml` which other apps they talk to, and Docktrine
gives them a stable name for each and enforces the rest. People join the
same network from their laptop or phone and reach the private services
their access allows.

## Why

- A database or collector used by apps on other nodes needed a
  [private route](../routes.md#private-routes): an admin allowed a gateway
  port, clients hard-coded `10.88.0.1:5432`, and two databases couldn't
  both use 5432.
- A private route is open to the whole network. What may use it is a
  matter of nodes, not of apps.
- Nobody could reach a private service from their own machine without a
  shell on a node.

## Decisions

### Both sides agree

The provider lists who may connect (`private: … allow:`), the consumer
declares what it uses (`uses:`). `uses` without a matching `allow` is a
*pending* link: the consumer deploys, with a warning, and can't connect.
Someone who may deploy the provider can grant or revoke a link live, from
the UI, CLI or MCP, with no deploy; a revocation wins over `allow` until
it's lifted. What the files say is read from the current deployments, so
it can't differ from what runs; only live grants and revocations are
stored (`app_links`). While a consumer deploys, its links are those of
what it runs and of what it's coming to use, so new names are open before
its containers start.

### Names and addresses

An environment with `private:` gets one address for as long as it exists,
and the name `<environment>.<app>.internal` (dotted, so `shop-prod`/`db`
and `shop`/`prod-db` can't collide). No interface holds the address: the
gateway's agent redirects it to a port of the service's own (20000 to
24999) that the load balancer listens on. Each service keeps its natural
port, replicas and failover work, and the load balancer never binds an
address that's missing before `wg0` is up after a reboot, which would take
the public sites down with it. Containers get the names as host entries;
devices get them from the network's DNS.

### How rules are enforced

A container's packets leave its node with the node's address, so the
gateway can't tell two apps on one node apart. So rules live in the
agent's firewall, in three layers: on the consumer's node by the bridge a
packet comes from (which a container can't fake), on the gateway by
member (WireGuard ties each address to a key), and around the back, where
a service's published port on its node is open to the gateway alone. A
change of access never reloads Caddy, and a revocation cuts open
connections. Between a consumer and a provider on the same node the agent
sends the address straight to the container, so it keeps working with the
gateway down.

This needs a network per environment, `docktrine-<app>-<environment>`, from
a pool of /26 subnets in `10.89.0.0/16` (Docker's default pool ends at
about 30 networks). Containers leave by their own network, through a
higher `GwPriority` (Docker 28 or later). The node's ingress joins each
one. Containers with the host's network count as the node, which may not
open services.

### Turning isolation on

Private services enforce their rules from day one. Closing the shared
`docktrine` network, and what apps already do over it and over old private
routes, is a switch per node: off on upgrade, on for new nodes, with a
report first. The report samples connections with a temporary `bridge`
nftables table (Docker doesn't load `br_netfilter`, so iptables never sees
traffic within a bridge) and suggests the `private:`/`uses:` lines. On,
containers leave the shared network with no restart.

### Devices

A device is a member that belongs to a user and uses the standard WireGuard
apps. The browser or the CLI makes the key pair; Docktrine only gets the
public key and never shows the config again. A device has its owner's
access through the new **Connect** permission (`apps.connect`), scoped like
the others, and reaches nothing else: not nodes, not Docktrine, not other
devices. On the gateway every packet from a device is dropped in the
**raw** table unless a rule above lets it in, so a change of access cuts
what was open within a second. Keys expire after 90 days by default.
Suspending a user takes their devices off the gateway but keeps them.

The gateway's agent answers DNS to devices only: the `.internal` names and
private hostnames each device may reach, `NXDOMAIN` for other `.internal`
names, and everything else passed on to the gateway's resolver.

### docktrine connect

For a machine without WireGuard or root, the CLI runs WireGuard itself
(wireguard-go with netstack) as a temporary device with a 2-minute lease it
renews, and forwards services to local ports. A killed CLI leaves nothing
behind after at most 2.5 minutes.

### Private hostnames

`http: { private: true }` keeps a hostname's public name and certificate,
but the load balancer answers it only to devices allowed in, by a matcher
of ours fed through the admin API (`PUT /docktrine/private/<route>`, kept on
disk for restarts), so a change of access isn't a config change. Everyone
else gets what an unknown hostname gets, on port 80 too. Certificates come
over HTTP-01, or DNS-01 with a DNS provider, which makes the public address
record optional.

### Nodes' agents follow the gateway

Every push of a node's config first brings its `docktrine-wg` to the
gateway's image; the key and `wg0` outlive the container. Not on a node
running wireguard-go, whose tunnel goes with the container and is the way
to its Docker: that one, and one that can't pull, are upgraded by hand.

## Future improvements

- `docktrine connect` uses addresses, not the network's DNS, and its first
  handshake takes about 5 s (the gateway gets the peer just after
  wireguard-go's first try).
- MCP tools for devices and for `GET /network/services`.
- Upgrading a wireguard-go node's agent from Docktrine, through a one-off
  container on the node that swaps it.
- UDP through `connect` against a real service, and the isolation report
  before a move, on the bed (both only tested in part).
- The Network page's members table as cards on phones, like the devices.
- Not in this milestone: Docktrine's UI or nodes' SSH on the network only,
  machines behind a node, a device's internet traffic through the gateway,
  rules by method or path, more than one gateway, and connection strings
  ([managed databases](managed-databases.md)).
