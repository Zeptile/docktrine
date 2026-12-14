# Runbook: turning on the WireGuard network at prd1-tor

The step-by-step plan for turning on Docktrine's private network on the
real gateway, prd1-tor, and moving its nodes onto it one at a time, each
with a check and a way back. The background is in
[WireGuard network (phase 2)](load-balancer.md#wireguard-network-phase-2)
and the user guide, [The private network](../network.md).

It runs in a normal session with the user there. Nothing here has been run
on prd1-tor yet; it was rehearsed on a local copy (see
[Rehearsal](#rehearsal)).

## Rules for the session

- **One node at a time**, and the user says yes before each move. A move
  restarts nothing on the node except, for a node whose ingress listens on
  `127.0.0.1` only (an SSH tunnel's end), its ingress, which blinks every
  app on it for a second or two. Pick a quiet time for those.
- **Hands off the apps.** Nothing here redeploys, restarts or edits an app
  (gymstrack, kimai, gitea, ...). `notes/dev` can be redeployed freely.
- **Check before going on.** Every phase has a check; if it fails, take
  that phase's way back first and look afterwards.
- Commands run as root on prd1-tor (`ssh prd1-tor`, then `sudo -i`), with
  the `docktrine` CLI and the `api` helper from the
  [phase 1 runbook](lb-migration-prd1-tor.md#before-the-day) (Docktrine on
  `127.0.0.1:3000`), unless they say "on the node".
- `<node>` and `vX.Y.Z` are placeholders.

## Before the day

1. **A release with the network.** The user tags it; check both images
   exist for amd64:

   ```sh
   docker manifest inspect ghcr.io/zeptile/docktrine:vX.Y.Z >/dev/null && echo ok
   docker manifest inspect ghcr.io/zeptile/docktrine-wg:vX.Y.Z >/dev/null && echo ok
   ```

   Nodes pull `docktrine-wg` too: an arm64 node (a Raspberry Pi, a Mac
   mini) needs the arm64 build (`release-arm64`), or its move fails at
   "pulling" (cleanly, nothing changes).
2. **A DNS name for the gateway**, e.g. `wg.zeptile.software`: an A record
   to prd1-tor's public address, **DNS only** (Cloudflare's proxy carries
   no UDP). Check from the laptop: `dig +short wg.zeptile.software`.
3. **UDP 51820 open in the provider's firewall** in front of prd1-tor, if
   it has one. The host's own firewall is phase 2.

## Phase 0: survey (read-only)

```sh
docktrine version
docktrine nodes list                   # HOST and INGRESS of every node
docktrine network status               # "The network is off" before phase 2
ip route | grep '^10\.88\.'            # must print nothing: the network's range
ufw status verbose 2>/dev/null; firewall-cmd --state 2>/dev/null
uname -r                               # 5.6 or later has WireGuard
```

Write down for each node:

- **Its kind.** `unix://` (the `local` node, Docktrine's own socket): it
  stays as it is, it needs no network. `ssh://` to prd1-tor's own address:
  the gateway added as a node, which can't move (it's the hub; `network
  join` refuses it). `ssh://` elsewhere: a node to move.
- **Its ingress.** `INGRESS` at its public address, or at `127.0.0.1:<port>`
  (an SSH tunnel the gateway runs to it: find it with `ps aux | grep 'ssh.*-L'`
  and `systemctl list-units | grep -i tunnel`). A tunnel node's move
  restarts its ingress; see the rules.
- **Its apps' hostnames**, and one to check after the move (curl it).
- **Its kernel and the range**, on the node: `uname -r`, and `ip route |
  grep '^10\.88\.'` must print nothing. If any machine uses `10.88.0.0/16`,
  pick another range for phase 2 (`--cidr 10.99.0.0/16`).
- **A way in that isn't Docktrine** (the provider's console, or your own
  SSH), in case a move goes wrong in a way Docktrine can't undo.

## Phase 1: upgrade Docktrine

As in the [phase 1 runbook](lb-migration-prd1-tor.md#phase-1-upgrade-docktrine):

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/download/vX.Y.Z/install.sh | bash -s -- --upgrade vX.Y.Z
```

**Check:** `docktrine version` says vX.Y.Z on both lines, `docktrine
network status` says the network is off, and `docker ps` shows no
`docktrine-wg`. The upgrade must not have turned anything on (the
installer ignores `--wireguard` options on an upgrade and says so).

**Way back:** the installer's rollback (it printed the backup it took).

## Phase 2: turn the network on

```sh
ufw allow 51820/udp comment docktrine-wg       # if ufw is active
# or: firewall-cmd --permanent --add-port=51820/udp && firewall-cmd --reload
docktrine network enable --endpoint wg.zeptile.software
```

**Check** (wait 30 seconds: the loop reads handshakes back every 30):

```sh
docktrine network status        # gateway up, docktrine up, "config applied"
ip -br a show wg0               # 10.88.0.1/16
docker exec docktrine-wg wg show wg0
```

and that the apps still answer (curl two or three hostnames): turning the
network on adds a chain to `FORWARD` and nothing else.

**Way back:** `docktrine network disable` (no node is on it yet), and
`ufw delete allow 51820/udp`.

## Phase 3: each node, one at a time

Before: curl one of the node's hostnames, and `docktrine nodes list`.

```sh
docktrine network join <node>
```

It takes about a second when all is well, and up to a minute when the
node's packets don't reach the gateway (then it fails with "no handshake"
and changes nothing). Nothing else on the node changes; its public SSH
keeps working.

**Check:**

```sh
docktrine network status        # <node> up (after up to 30 s), a recent handshake
docktrine nodes list            # HOST and INGRESS at its 10.88.0.x address
api "$A/containers?server=<node>" | head -c 300   # Docker over the tunnel
curl -sI https://<a hostname on it>/ | head -1
```

Leave it a day before the next node, or before phase 4 on this one.

**Way back:** `docktrine network leave <node>`. It checks SSH and Docker at
the old address first (and stays on the network if they don't answer),
puts SSH, the ingress and the routes back, and takes the agent off the
node. About a second.

## Phase 4: afterwards, per node

Each its own decision with the user, days later, once the node has run on
the network without trouble:

- **Retire its SSH tunnel**, if its ingress had one: stop the tunnel's
  service on prd1-tor. Routes stopped using it at the move.
- **Close its public SSH** (on the node: `ufw delete allow 22/tcp`, or the
  provider's firewall). After that, `network leave` fails its first check
  and leaves the node on the network (it takes about a minute and a half to
  say so), so the way back is to open SSH again first. Keep the console.
- **Its ingress's public port**: `docktrine nodes ingress <node> --port
  <port>` publishes it on the private address only. It restarts Traefik,
  so every app on the node blinks: a quiet time.
- **Intermittent**: a machine that sleeps (a home desktop) gets `docktrine
  network set <node> --intermittent`, so it shows as asleep, not down, and
  raises no alert.

## If something goes wrong

- **A move fails:** it undid itself; the error says which check failed.
  "no handshake": UDP 51820 doesn't reach prd1-tor (the provider's
  firewall, or the DNS name). "pulling": the node can't get the agent's
  image (its architecture, or the registry).
- **A node on the network stopped answering:** `docktrine network status`
  (its status and last handshake), then "A node that went quiet" in
  [the playbooks](../network.md#a-node-that-went-quiet). With its public
  SSH still open, `network leave` brings it back.
- **The gateway's agent:** `docktrine network status` shows the hub's
  error; `docker logs docktrine-wg`. Removing the container is safe:
  `wg0` outlives it, and Docktrine recreates it within 30 seconds.

## Rehearsal

Run on 2026-12-14 against a local copy, built from this branch with fake
release tags (v0.2.98, v0.2.99): three privileged `docker:dind` containers
on one Docker network, the gateway (`172.31.90.10`) and nodes A (`.20`)
and B (`.21`). The gateway got Docktrine v0.2.98 from the real installer
(`--no-lb --public`), with the `DOCKTRINE_NETWORK_*` lines taken out of
`.env` to match an install from before them; node A joined the old way
with the real join command, and `nginx:1.27-alpine` was deployed to it as
app `who`. `wg.s9.test` stood in for the DNS name (`extra_hosts` in
Docktrine's compose file, `/etc/hosts` on the nodes). Then everything was
removed.

What it changed: the check after phase 2 waits 30 seconds (Docktrine's own
member showed `joining` at first though its handshake was done), and the
gateway's own machine as a node: the first try would have run `down` on
the hub's agent, so `network join` now refuses it before touching
anything.

Phase 1, the upgrade, with `--wireguard-endpoint` given on purpose:

```
! Docktrine is already installed, so the --wireguard options are ignored.
  Turn the network on with: docktrine network enable --endpoint <this machine's public name>
✓ Backed up data/ and .env to /opt/docktrine/backups/data-v0.2.98-20261214-062200.tar.gz
✓ Upgraded Docktrine to v0.2.99
$ docktrine network status
The network is off. Turn it on with: docktrine network enable --endpoint <the gateway's public name>
$ docker ps --format '{{.Names}}'
docktrine
```

Phase 2 (`ip route` had nothing in `10.88.0.0/16` on any machine):

```
$ time docktrine network enable --endpoint wg.s9.test
The network is on: 10.88.0.0/16, with the gateway as its hub (wg.s9.test:51820/udp).
real	0m 0.29s
$ docktrine network status          # 30 s later
Hub:       docktrine-wg (ghcr.io/zeptile/docktrine-wg:v0.2.99), running, kernel, config applied
gateway    10.88.0.1   up       (the hub)
docktrine  10.88.0.2   up       ...  172.18.0.2:60876
```

Phase 3, node A (public ingress), its check, the way back and again:

```
$ time docktrine network join node-a
node-a is on the network: Docktrine reaches it at ssh://docktrine@10.88.0.16.
real	0m 0.76s
$ docktrine nodes list
node-a (default)  ssh://docktrine@10.88.0.16  10.88.0.16:8880
GET /api/containers?server=node-a 200 0.035s, 0.029s, 0.026s
who via 10.88.0.16:8880 from the gateway: 200
$ iptables -S DOCKTRINE-WG-INPUT        # on node A
-A DOCKTRINE-WG-INPUT -s 10.88.0.2/32 -p tcp -m tcp --dport 22 -j ACCEPT
-A DOCKTRINE-WG-INPUT -s 10.88.0.1/32 -p tcp -m tcp --dport 8880 -j ACCEPT
$ time docktrine network leave node-a -y
node-a left the network: Docktrine reaches it at ssh://docktrine@172.31.90.20 again.
real	0m 0.36s
who via public ingress: 200
$ time docktrine network join node-a
node-a is on the network: Docktrine reaches it at ssh://docktrine@10.88.0.17.
real	0m 0.78s
```

The gateway added as an SSH node (`gw-self`, joined with `--network=false`):

```
$ docktrine network join gw-self
that node is the gateway: gw-self runs the gateway's docktrine-wg, so it's the gateway's own machine, on the network already as 10.88.0.1
real	0m 0.14s
```

(the hub kept its two peers and `wg0`). A new machine, node B, joined over
the network with the default command in 7 seconds ("This node is
10.88.0.18 on Docktrine's WireGuard network").

Phase 4 on node A, public SSH dropped on the node:

```
public ssh closed
GET /api/containers?server=node-a 200 0.035s
$ time docktrine network leave node-a -y
Docktrine can't reach node-a at its old address ssh://docktrine@172.31.90.20, so it stays on the network: ...
real	1m 35.73s
```

The end state: three peers on the gateway, every member up. Latency and
throughput are in [the user guide](../network.md#performance).
