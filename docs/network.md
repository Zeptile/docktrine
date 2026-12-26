# The private network

Moving nodes of an existing install onto it: [migrating.md](migrating.md#4-move-nodes-to-the-private-network).

Docktrine can run one private WireGuard network for the gateway, your nodes,
itself and your own devices. The gateway is its hub; nodes dial out to it,
so they need no open port, and they can change IP or sit behind NAT. On it:

- **Apps reach each other's private services** by name, such as
  `prod.shop-db.internal:5432`, when both sides say so in `docktrine.yaml`
  ([below](#private-services)). Everything else between apps can be closed,
  node by node ([isolation](#isolation)).
- **People dial in** from a laptop or phone with the standard WireGuard
  apps ([devices](#your-devices)), or with `docktrine connect` and nothing
  installed ([below](#docktrine-connect)), and reach what their access
  allows.

The **Network** page has three tabs. **Nodes** shows the gateway and every
node with its address, status, last handshake, traffic and whether its apps
are isolated; a node opens to change any of it. **Links** shows which apps
may open which private services, and **Devices** everyone's devices.
`docktrine network` shows the members.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/network-dark.png">
  <img src="assets/screenshots/network-light.png" alt="The Network page: a summary, the gateway, and every node with its status, traffic and whether its apps are isolated">
</picture>

Statuses: **up** (a handshake in the last 3 minutes), **stale** (3 to 10),
**down** (over 10: a `network-member` alert), **asleep** instead of stale
or down for a node marked intermittent (no alert), **joining** before the
first handshake. A gateway whose agent stops or refuses its config raises
`network-hub`. Both alerts resolve by themselves.

## Turning it on

You need a DNS name that points at the gateway (the machine Docktrine runs
on), e.g. `wg.example.com`. Nodes dial in to it on UDP 51820, so it can't
be a name behind a proxy that carries only HTTP, such as Cloudflare's
orange cloud: make it a plain A record. If the gateway's address changes,
change the record; nodes follow it within a few minutes.

**A new install:** give the installer the name.

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh |
  sudo bash -s -- --wireguard-endpoint wg.example.com
```

It opens UDP 51820 in ufw or firewalld, writes `DOCKTRINE_NETWORK_ENDPOINT`
to `.env`, and Docktrine turns the network on at its first start
(`--wireguard-port` for another port). That setting is read once: turned
off later, the network stays off. `--wireguard` alone opens the port and
asks for the name, or leaves the network for later.

**An existing install:** upgrading never turns the network on. When you
want it, on the gateway:

```sh
sudo ufw allow 51820/udp          # or: firewall-cmd --permanent --add-port=51820/udp && firewall-cmd --reload
docktrine network enable --endpoint wg.example.com
docktrine network status          # gateway up, in sync
```

A firewall in front of the machine (your cloud provider's) must let UDP
51820 in too; the first node's join says so when it gets no handshake.
`--cidr` picks another private range when `10.88.0.0/16` is taken where
the gateway or a node is (Docktrine checks and refuses a clash). `network
disable` turns it off again, once no node is on it.

Docktrine joins through that name too, from its container on the gateway. On
a gateway behind a router (a home connection with UDP 51820 forwarded), the
router has to send traffic for its own public address back inside (NAT
loopback, or hairpin NAT). Without it nodes show **up** but Docktrine can't
reach them: point the name at the gateway's local address for the machine
itself, with `extra_hosts` on Docktrine's service in its compose file.

Nodes can't reach each other through the gateway, and over the tunnel they
can open only what it already serves: the load balancer's ports (80, 443 and
those of TCP and UDP routes) and Docktrine's own, where the gateway's
firewall allows them. Its SSH and anything else listening there are
blocked, as is going through it to another network. Docktrine, and replies
to the gateway's own connections, aren't limited. For one node's apps to
reach a service on another, make it a [private service](#private-services).
(The older way, a [private route](routes.md#private-routes), opens a gateway
port to every node: [moving off them](migrating.md#moving-off-private-routes).)

The gateway's kernel needs WireGuard (Linux 5.6 or later has it). Nodes
without it fall back to wireguard-go, which needs `/dev/net/tun`.

## Joining nodes

- **A new machine:** **Nodes → Add node** (or `docktrine nodes join`)
  gives a command to run on it. While the network is on, the node joins
  over it: it dials out to the gateway, opens no port at all, and
  Docktrine reaches its SSH and Docker, and the load balancer its apps,
  at its private address. `--network=false` joins it the old way.
- **A node Docktrine already reaches over SSH:** `docktrine network join
  <node>` (or **Move to the network** on Nodes). Docktrine starts the agent
  on it, waits for a handshake, checks SSH, Docker and the ingress over the
  tunnel, and only then switches the node's SSH and its apps' routes to
  the private address. If a check fails, everything goes back and the
  error says which one. Nothing on the node restarts except its ingress
  when it listened on given addresses only (an SSH tunnel's `127.0.0.1`),
  which then listens on the private address too.
- **The way back:** `docktrine network leave <node>` checks the old
  address first, then puts SSH, the ingress and the routes back as they
  were and takes the agent off the node. A node that joined over the
  network has no old address: remove it instead (`docktrine nodes
  remove`).

Leaving or removing a node also deletes its key, so if it joins again it's
with a new one. A node that was off when it was removed still has its old
key and config: it can't use them (the gateway dropped its peer), and
joining again asks you to clear them first, with `docker exec docktrine-wg
docktrine-wg down forget` on the node.

The gateway's own machine is the network's hub: it can't join as a node
too (if you added it as an SSH node, `network join` refuses it). A `local`
node (Docktrine's Docker socket) needs no network.

### Once a node has run on it for a while

Docktrine doesn't close what the node used before, so the way back keeps
working. When you no longer need it:

- **An SSH tunnel to the node's ingress** (`ssh -L` on the gateway, from
  before the network): stop it and remove its service. Routes stopped using
  it when the node moved.
- **The node's public SSH:** Docktrine now comes over the tunnel, from
  `10.88.0.2` only. Close port 22 to the outside (e.g. `ufw delete allow
  22/tcp`), keeping a way in of your own (your provider's console, or SSH
  over another path). After that, `network leave` fails its first check
  (the old address doesn't answer) and leaves the node on the network. On a
  node with firewalld, removing SSH from its zone blocks it in the tunnel
  too: first put `wg0` in the trusted zone (`firewall-cmd --permanent
  --zone=trusted --add-interface=wg0 && firewall-cmd --reload`). The
  agent's own rules still let in only Docktrine and the gateway.
- **The ingress's public port:** a node that moved still publishes it where
  it did before. Reinstalling the ingress (`docktrine nodes ingress <node>
  --port <port>`) publishes it on the private address only; it restarts
  Traefik, so every app on the node blinks.

### Performance

Requests to apps cost the same over WireGuard as over an SSH tunnel (about
0.5 ms on a LAN), and new connections are a little quicker, since there's no
SSH channel to open. WireGuard runs in the kernel on the gateway and nodes,
and unlike one SSH connection it has no per-connection window capping bulk
transfers over long links. Docktrine's own calls to a node's Docker are a few
milliseconds slower than SSH, which only shows in deploys and logs.

## Private services

An app lists in `private:` the ports other apps may open and who may open
them; the apps that connect list it in `uses:`. Both must agree. The
manifest's [Private services](manifest.md#private-services) has every key;
in short:

```yaml
app: shop-db
environments:
  prod:
    private:
      - port: 5432
        allow: [shop/prod]
```

```yaml
app: shop
environments:
  prod:
    uses: [shop-db/prod]       # DATABASE_URL=postgres://…@prod.shop-db.internal:5432/shop
```

- **One name per environment**, `<environment>.<app>.internal`, with an
  address of its own on the network that stays while the environment
  exists. Two databases can both be on 5432. Connections go through the
  load balancer on the gateway, to every replica, with health checks; a
  client on the same node as a replica goes straight to it, and keeps
  working while the gateway is down.
- **Rules are in each node's firewall**, applied by its agent: a container
  of an app that doesn't use the service is refused, whatever node it's
  on, by name, by address and at the node port behind it. A change of
  access applies within seconds, restarts nothing, and cuts the
  connections it closes.
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/network-links-all-dark.png">
  <img src="assets/screenshots/network-links-all-light.png" alt="Every app and link at once: each app is a gear with an icon for what it runs, lines with arrows show who opens what, and links that are pending or revoked are dashed">
</picture>

- **A managed database** has a name here too, `shop-db.internal`, open only
  to the environments [linked to it](manifest.md#managed-databases) and to the
  devices of whoever has `databases.connect` on it.
- **Links** are allowed (both sides agree), pending (`uses` without the
  provider's `allow`: the deploy log warns, connections are refused) or
  revoked. An environment's page shows its private services, what it uses and
  who uses it. The Network page's **Links** tab shows every app and link at
  once; click an app to put it in the centre, with what opens it on the left
  and what it opens on the right, and **Show all** to go back. Whoever may
  deploy the provider can approve or revoke a consumer there, with
  `docktrine links approve|revoke|lift`, or from MCP,
  with no deploy.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/network-links-dark.png">
  <img src="assets/screenshots/network-links-light.png" alt="Links on the Network page: analytics in the centre, the three apps that open it on the left, one of them waiting for approval, the wiki it opens on the right, and the other apps further out">
</picture>

The nodes' agents must be as new as the gateway. Docktrine upgrades each
one the next time it pushes the node its config, keeping its key and
tunnel (a node on wireguard-go loses its tunnel for a few seconds). A node
that can't pull the image keeps its old agent: Docktrine's log says so, and
a deploy with `private:` fails there with `unknown field` until it's
upgraded by hand, as in [migrating](migrating.md#2-upgrade-each-nodes-agent).

### Isolation

Apps on one node share Docker's `docktrine` network, so without more they
can reach each other's containers directly, around the rules above. With
**isolation** on, each environment keeps only a network of its own (and
the ingress), and only declared links pass. New nodes start with it on;
nodes from before it are off, so an upgrade breaks nothing.

To turn it on for a node, open it on the Network page (**Check the
traffic**, then **Turn on**), or from the CLI:

1. `docktrine nodes isolation <node>` samples the node's connections for
   10 seconds (`--seconds`) and lists the apps that talk outside declared
   links, with the `private:` and `uses:` lines that would declare them,
   and the environments to deploy again first (those deployed before
   Docktrine gave each one its own network).
2. Add those lines and deploy, then run the report again until it's empty.
3. `docktrine nodes isolation <node> on`. Nothing restarts. `off` puts the
   apps back on the shared network, also without a restart.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/network-node-dark.png">
  <img src="assets/screenshots/network-node-light.png" alt="A node opened on the Network page: its connection, and isolation with a traffic check that found two connections outside declared links, each app with what it opens">
</picture>

Containers on the host's network, or deployed with [host
access](access.md#host-access), aren't covered either way.

### The node's own ports

Isolation is between apps. A container can also open what listens on the
node itself, such as an exporter or a database outside Docker, unless the
node's firewall refuses it. With a node's **own ports closed**, its
containers reach only the ones their app declares, in
[`host_ports:`](manifest.md#the-nodes-ports):

```yaml
app: monitoring
environments:
  prod:
    host_ports: [9100/tcp]
```

A node that joins over the network, with no other containers running on it,
starts with them closed. Others, those from before this and the machine
Docktrine runs on among them, start open. To close them, open the node on the
Security page (**Close them**, which first shows who connects), or from the
CLI:

1. `docktrine nodes host-ports <node>` samples the node's connections for 10
   seconds (`--seconds`, up to 60) and lists each app, or other container,
   that the node answered, with the port, the address dialed, and the
   `host_ports:` lines that would keep it open.
2. Add those lines and deploy, then run the report again until all it lists
   stays open.
3. `docktrine nodes host-ports <node> close`. Nothing restarts, and
   connections that aren't declared are cut. `open` undoes it.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/node-ports-dark.png">
  <img src="assets/screenshots/node-ports-light.png" alt="A node's own ports under Security: which containers opened them in ten seconds, the docktrine.yaml lines that keep them open, and Close the ports">
</picture>

**They close on trial.** Docktrine checks that it still reaches the node's
Docker, and the load balancer its ingress; on its own machine, that the load
balancer, Nginx Proxy Manager and the other nodes still answer. If one
doesn't, the ports open again. If Docktrine can't even reach the node to do
that, the node opens them by itself, 90 seconds after they closed.

What stays open with the ports closed:

- **Private services and managed databases**, by their own rules.
- **DNS**, when the node's resolver is one of its own addresses.
- **Ping**, and connections from the node to its containers.
- **Ports that containers publish**, where isolation decides. The exception is
  a port published on the client's own network: Docker passes that one through
  the node, so it's refused, and the report names the container. Connect to it
  by its name instead.
- **The load balancer's ports**, on the machine Docktrine runs on.
- **Docktrine's own networks**, there too: it reaches Nginx Proxy Manager or a
  tunnel through the machine. Another container on one of them is left out
  with it, and the report says which.
- **Containers on the host's network**, which reach every port. They're named,
  but what they open isn't listed.
- **Bridges that aren't Docker's**, such as one for virtual machines.

A cloud's **metadata addresses** (169.254.169.254 and the like) close too, and
can't be declared. With the ports open, the report lists who uses them; with
the ports closed it doesn't.

Only connections in use while it samples count, so sample longer, or again
when a nightly job runs. The node has to be on the private network, with an
agent as new as Docktrine. Leaving the network opens the ports.

## Your devices

A device is one of your machines on the network: a laptop or a phone, with
the WireGuard app for it. It reaches the private services, and the [private
hostnames](manifest.md#private-hostnames), of the environments you have the **Connect**
permission (`apps.connect`, which deployers and admins have) on, and the managed
databases you have `databases.connect` on, as your access changes. Nothing else: not nodes, not Docktrine, not other devices.
Only the network's range goes through the tunnel.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/devices-dark.png">
  <img src="assets/screenshots/devices-light.png" alt="My devices: a laptop and a phone with their addresses, last seen and when their keys expire, and the Add a device button">
</picture>

**Add one** under **My devices** in the account menu: give it a name, and
the browser makes its key, then shows the config to download and its QR
code to scan with the phone app. They're shown once: Docktrine only keeps
the public key. From a terminal:

```sh
docktrine network devices add laptop     # writes ./laptop.conf
sudo wg-quick up ./laptop.conf           # or import it into the WireGuard app
psql "postgres://shop@prod.shop-db.internal:5432/shop"
```

- **Names:** the config sends the device's DNS lookups to the gateway,
  which answers the `.internal` names and private hostnames the device may
  reach, says no such name for any other `.internal` one, and passes the
  rest on to its own resolver. `--no-dns` leaves that out, for those who
  would rather use addresses: `GET /api/network/services` lists them.
- **Expiry:** keys last 90 days, a setting on the Network page's Devices tab
  (`docktrine network devices expiry 30`, or `off`); a new length applies from
  each device's next renewal. You're warned 7 days before, by an alert;
  **Renew** (`devices renew`) makes the same config last another period, even
  once it has expired.
- **Last seen** is the device's last handshake.
- **Removing** a device (`devices remove`) stops its config for good.
  Suspending a user cuts their devices off until they're reinstated;
  removing the user removes them.
- `network.manage` sees and removes everyone's devices, on the Network page
  or with `devices list --all`.

## docktrine connect

For a machine without the WireGuard app, or without root, the CLI carries
private services to local ports, for as long as it runs:

```sh
docktrine connect shop-db/prod                 # 127.0.0.1:5432
docktrine connect shop-db/prod --port 15432    # 127.0.0.1:15432
docktrine connect shop-db/prod cache/prod      # both
docktrine connect shop-db                      # a managed database
docktrine connect                              # pick from a list
```

It runs WireGuard inside the CLI as a temporary device of yours, with your
access, and needs only UDP out to the gateway. Ctrl-C removes the device;
if the CLI is killed, it goes within about 2 minutes. After a sleep it
comes back as a new device. Clients connect to `127.0.0.1`, not to the
`.internal` name. The CLI looks that name up with the network's DNS, through
the tunnel, for each new connection (an answer is kept 30 seconds), so a
service that comes back at another address is followed; if the DNS doesn't
answer, it uses the address Docktrine listed.

## Rotating a node's key

Each member makes its own key; Docktrine only ever sees public keys.
`docktrine network rotate <node>` (or **Rotate key** in the node's panel on
the Network page, or MCP `rotate_keys`) gives a node a new one:

1. The node's agent makes the new key next to the old one.
2. The gateway swaps the node's peer to the new key (same address, same
   routes), and the node switches a few seconds later.
3. Once the gateway sees a handshake with the new key, it's the key. With
   none within a minute the node goes back to its old key, and within two
   the gateway does too, so the node stays reachable. The Network page
   shows why it failed.

A node that's asleep, stale or down can't be reached, so its rotation waits
(**key rotation pending**) and runs after its next handshake. To shut out a
key that may be stolen, don't rotate: remove the node with `docktrine nodes
remove`, which works whether or not the node answers and takes its peer off
the gateway within about 20 seconds. `docktrine network leave` does it too,
but only for a node whose old SSH address still answers. Only nodes' keys
rotate for now.

## Backing up the gateway's key

The gateway's private key never reaches Docktrine's database, so a backup
of `data/` doesn't hold it. It's in the Docker volume `docktrine-wg-data`
on the gateway. **If that volume is lost, every node is cut off**, because
each one only trusts the old key. Back it up once, after turning the network
on, and keep it as safe as `secret.key`:

```sh
docker run --rm -v docktrine-wg-data:/from:ro -v "$PWD":/to alpine tar -czf /to/docktrine-wg-data.tar.gz -C /from .
```

To move the gateway to another machine, restore it there before Docktrine
starts, along with `data/` and `.env`:

```sh
docker volume create docktrine-wg-data
docker run --rm -v docktrine-wg-data:/to -v "$PWD":/from:ro alpine tar -xzf /from/docktrine-wg-data.tar.gz -C /to
```

Then point the endpoint's DNS name at the new machine, and take the old one
off the network: nodes follow within a few minutes.

Without a backup, each node has to join again. One that moved over, and whose
old SSH address still answers: `docktrine network leave <node>`, then
`docktrine network join <node>`. Any other: remove it, run the `down forget`
command above on it from its provider's console, then join it as a new node.

## When a node goes quiet

1. **Check its status** on the Network page or with `docktrine network status`.
   **asleep** is an intermittent node that's away: nothing to do. **stale**
   often comes back by itself, since handshakes renew every two minutes.
   **down** raises an alert.
2. **Is the machine on and online?** The endpoint and last handshake say
   where and when the gateway last saw it. A node whose NAT address changed
   comes back on its next keepalive.
3. **Is the gateway healthy?** A `network-hub` alert means its agent stopped
   or refused its config, which strands every node.
4. **Firewalls and DNS.** The gateway, and any cloud firewall in front of it,
   must let the UDP port in, and the node must be able to send UDP out. The
   endpoint's DNS name must still point at the gateway.
5. **A laptop or home machine that sleeps:** mark it intermittent on the
   Network page so it shows as asleep and stops alerting.

A failed key rotation leaves both sides on the old key, so the node stays
reachable. The usual cause is UDP blocked in one direction: go through the
list above before trying again.
