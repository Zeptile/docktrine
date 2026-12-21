# Private services and dial-in

**Status:** planned · **Depends on:** [load balancer](load-balancer.md) and
its WireGuard network ([how it works today](../network.md))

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
- **Live grants.** Someone who may deploy the provider can approve or
  revoke a link from the UI, CLI or MCP, with no deploy. A grant is kept
  apart from the file and shown as such. A revocation wins over `allow`
  until it's lifted. Every change is in the audit log.
- Private hostnames: `http: { private: true }` ([below](#private-hostnames)).

## Names and addresses

An environment with `private:` gets one address on the network, for as long
as it exists, and the name `<environment>.<app>.internal`. Dotted, because
`shop-prod`/`db` and `shop`/`prod-db` would otherwise share a name.
`.internal` is reserved for private use.

- Nodes take addresses from the bottom of the range, services and devices
  from the top down. The same table remembers released ones.
- The gateway holds the service addresses on `wg0`. The load balancer
  listens there, so each service has its natural port, replicas and
  failover work, and the gateway's app ports aren't involved.
- Containers get the names of what they use as host entries
  (`ExtraHosts`). The address never changes, so nothing needs updating.
- Devices resolve them through the [network's DNS](#names-on-devices).

## How rules are enforced

A container's packets leave its node with the node's address, so the
gateway can't tell two apps on one node apart. Two layers:

1. **On the consumer's node**, the agent matches the bridge a packet comes
   from (`-i <bridge>`: a container can't fake that) with the service's
   address and port. Only the bridges of allowed environments pass; every
   other forwarded packet to a service address is dropped.
2. **On the gateway**, the agent lets a service's port in only from nodes
   running an allowed consumer, and from allowed devices. WireGuard ties
   each source address to a key.

This needs a network per environment, instead of the one all apps on a
node share: `docktrine-<app>-<environment>`, made by Docktrine from a pool
of small subnets (Docker's default pool runs out at about 30 networks). The
node's ingress joins each one, to route its hostnames.

Revoking a link also cuts its open connections (conntrack). A node that's
offline keeps its last rules; the gateway's side applies at once.

**On the same node**, the agent sends a service's address straight to the
container instead of through the gateway: no detour, and it keeps working
with the gateway down.

**Not covered:** containers with the host's network, or deployed with host
access. They count as the node itself, which may not open services.

### Turning isolation on

Private services enforce their rules from the first day. Closing what apps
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
  seconds; disabling a user drops their devices.
- **Nothing else:** not nodes, not Docktrine's own port, not other devices.
  Only the private range goes through the tunnel (split tunnel).
- Everyone manages their own devices. `network.manage` sees and removes all.

### Names on devices

The gateway's agent answers DNS on its private address, to devices alone.
It knows `.internal` names and private hostnames, and only answers those the
device may reach. The WireGuard apps send every lookup to a tunnel's DNS
server, so others are passed on to the gateway's own resolver. A config can
be made without DNS, for people who would rather use addresses.

### docktrine connect

For a machine without WireGuard or root:

```sh
docktrine connect shop-db/prod              # 127.0.0.1:5432
docktrine connect shop-db/prod --port 15432
```

WireGuard runs inside the CLI (wireguard-go with netstack, as in
Docktrine itself) as a temporary device, removed when the command ends or
stops renewing.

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

## Storage

- `private_services`: environment, address, and its ports with their node
  port.
- `app_links`: consumer, provider, whether the file allows it, and the live
  grant or revocation with who and when.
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

## To verify first

Step 1 of the build settles these, and changes this page if one fails:

1. Two services on 5432 at two addresses, plus a public route on 5432, in
   one Caddy config; the same for UDP, which can't match its local address.
2. Caddy starting before `wg0` has its addresses, after a reboot.
3. Bridge rules in `DOCKER-USER` with Docker 29 on ufw, firewalld and no
   firewall; and that a container can't get around them through its node's
   published ports.
4. A subnet pool that doesn't clash, and the ingress on 60 networks.
