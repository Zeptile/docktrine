# The private network

Moving nodes of an existing install onto it: [migrating.md](migrating.md#4-move-nodes-to-the-private-network).

Docktrine can run one private WireGuard network for the gateway, your nodes
and itself. The gateway is its hub; nodes dial out to it, so they need no
open port, and they can change IP or sit behind NAT. The **Network** page
shows every member with its address, status, last handshake, endpoint and
traffic; `docktrine network` shows the same.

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
to the gateway's own connections, aren't limited.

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

From the gateway to an app behind a node's ingress (nginx, measured
2026-12-14 on an Apple M1 Max, arm64, with
[oha](https://github.com/hatoo/oha) and curl; two runs agreed within a few
percent):

| | SSH tunnel | WireGuard | Public address |
| --- | --- | --- | --- |
| Request, connection kept alive (p50 / p99) | 0.50 / 3.5 ms | 0.53 / 3.5 ms | 0.29 / 1.8 ms |
| Request on a new connection (p50) | 1.11 ms | 0.82 ms | 0.50 ms |
| Download, one stream | 738 MiB/s | 445 MiB/s | 868 MiB/s |
| With 20 ms between them: request kept alive (p50) | 22.3 ms | 21.9 ms | 21.5 ms |
| With 20 ms: request on a new connection (p50) | 44.7 ms | 43.2 ms | 42.6 ms |
| With 20 ms: download, one stream | 88 MiB/s | (see below) | 127 MiB/s |

Docktrine's own calls to a node's Docker (listing its containers, 30 in a
row): 27 to 28 ms median over WireGuard, 22 ms over SSH directly.

Requests cost the same either way. A new connection is quicker over
WireGuard, which has no SSH channel to open. Between containers on one
machine the SSH tunnel moved bulk data faster; either is far more than a
gateway's link. Over a real link, one SSH connection is capped by its
window, about 2 MB per round trip (88 MiB/s measured at 20 ms; by the same
sum about 20 MB/s at 100 ms), and WireGuard has no such cap. The 20 ms runs added the delay with Linux's `netem`,
which costs per packet: WireGuard's unbatched packets got 50 MiB/s through
it, and so did the public path with batching (GSO) turned off, so that row
measures `netem`, not WireGuard. Measure a real link with a large file
through both paths.

WireGuard runs in the kernel on the gateway and the nodes, so the load
balancer's traffic to apps costs little. Docktrine's own traffic (SSH to
nodes, Docker's API) goes through WireGuard in its own process, which is
slower but small: deploys and logs, not your users' requests.

## Rotating a node's key

Each member makes its own key; Docktrine only ever sees public keys.
`docktrine network rotate <node>` (or **Rotate key** on the Network page,
or MCP `rotate_keys`) gives a node a new one:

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

## Playbooks for assistants

An assistant with the [MCP server](mcp.md) follows these. Moving a node,
removing a member and rotating keys need `network.manage`, and `confirm`
set to the node's name: ask the user first.

### Joining a node over the network

1. `list_network`: is the network on, and is the gateway up with its config
   applied (`hub.in_sync`, no `hub.error`)? If it's off, the user turns it
   on (`docktrine network enable --endpoint <name>`) and opens the UDP port
   on the gateway's firewall (`firewall` lists the commands).
2. A new machine: give the user the join command (`docktrine nodes join`);
   it joins over the network by default, with no inbound port on the node.
3. A node Docktrine already reaches over SSH: `join_network`. It checks SSH,
   Docker and the ingress over the tunnel before switching, and undoes
   everything if a check fails.
4. Check: `list_network` shows the node `up` with a recent handshake, and
   `node_health` answers.

### A node that went quiet

1. `list_network`: what's its status? **asleep** is an intermittent node
   that's away: nothing to do. **stale** may come back by itself (a
   handshake renews every two minutes); **down** is an alert.
2. Is it on at all? Ask the user whether the machine is running and online.
3. `endpoint` and `last_handshake_at`: where the gateway last saw it, and
   when. A node behind a NAT that changed address comes back by itself on
   its next keepalive.
4. The gateway: `hub.error` and `hub.state` in `list_network`, and
   `list_alerts` for `network-hub`. A gateway that isn't up strands every
   node.
5. The firewall: the gateway's (and its cloud provider's) must let the UDP
   port in, and the node must be able to send UDP out. The gateway's DNS
   name must still point at it: `check_dns` it.
6. A laptop or a home machine that sleeps: suggest `set_member` with
   `intermittent: true`, so it shows as asleep and stops alerting.

### Rotating keys

1. `list_network`: is the node `up`? If not, tell the user the rotation
   will wait until it's back.
2. With the user's go-ahead, `rotate_keys` (`confirm` = the node's name).
   It waits up to two minutes and says how it ended.
3. An error means no handshake with the new key: both sides went back to
   the old one, and the node is still reachable. Go through "A node that
   went quiet" (UDP blocked one way is the usual cause) before trying
   again.
4. A key that may be stolen: rotating isn't enough while the thief can
   still use the old one. Remove the node from Docktrine to cut it off, or,
   if it moved over and its old SSH address still answers, `remove_member`.
   Either way it gets a new key when it joins again.
