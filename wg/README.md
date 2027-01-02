# docktrine-wg

The agent that runs WireGuard on Docktrine's gateway (and, from phase 2's
step 5, on nodes). Design: [WireGuard network](../docs/roadmap/load-balancer.md#wireguard-network-phase-2).

It runs with the host's network, a read-only filesystem, no new privileges
and two capabilities: `NET_ADMIN`, and `NET_RAW` for `iptables-legacy`. The
gateway's also has `NET_BIND_SERVICE`, for the network's DNS. It makes the kernel's
`wg0` in the host, so the tunnel outlives the container: stopping or
upgrading it leaves the network up. When the kernel has no WireGuard, it
starts `wireguard-go` on `/dev/net/tun` instead (that interface goes with
the container). Its state is one volume, `/var/lib/docktrine-wg`: the
private key (made on first start, `0600`, never sent anywhere) and the
config it last applied.

Docktrine drives it with `docker exec`:

| Command | What it does |
| --- | --- |
| `docktrine-wg` (`run`) | The daemon: applies the saved config at start and every 30 s (`DOCKTRINE_WG_INTERVAL`), so a restarted host or a peer or rule changed by hand comes back |
| `docktrine-wg apply` | Applies the config on stdin (`internal/wgnet`'s `Config`, as JSON) and saves it; idempotent, and prints what changed |
| `docktrine-wg status` | JSON: public key, the applied config's hash, the interface (kernel or wireguard-go, listen port) and each peer's endpoint, last handshake and traffic |
| `docktrine-wg ports` | JSON: the host's firewall (`iptables`, `firewalld` or `unknown`), the config's `ports` and whether each is open now, the last error opening them, and the sockets bound on the host (from `/proc/net`) |
| `docktrine-wg down` | Removes `wg0`, its firewall chains, the ports it opened and the saved config; keeps the key |
| `docktrine-wg down forget` | The same, and deletes the key: for a node that leaves the network |
| `docktrine-wg overlaps <cidr>` | The host's routes that the CIDR would clash with |
| `docktrine-wg sample [seconds]` | JSON: the tcp and udp connections between addresses seen on the host's bridges for that long (10 s), for isolation's report (`flows`), and what containers open on the host itself (`node`, `samplenode.go`), for the report on its ports; tables of its own, removed after |
| `docktrine-wg probe <host:port>` | The HTTP status the address answers with, from the host's network (on the gateway: the load balancer's path to a node's ingress) |
| `docktrine-wg socket` | A mode of its own, in a container of its own ([below](#the-ingresss-socket-filter)): the filter between a node's ingress and Docker's socket |
| `docktrine-wg send` | Another mode, in a container beside a volume: packs and encrypts it and sends it to where backups go (`internal/storage/sending`). Docktrine is at the other end of its input and outputs |
| `docktrine-wg disk` | Another mode, in a container beside a directory of the node: keeps and reads objects there, for backups of other nodes (`internal/storage/nodedisk`). Docktrine is at the other end, as above |
| `docktrine-wg socket check` | Whether that filter answers, and Docker behind it |
| `docktrine-wg names` | Another mode of its own ([below](#names-for-containers-in-gvisor)): DNS for an environment's containers in gVisor |
| `docktrine-wg names check` | Whether it answers |
| `docktrine-wg rotate` | Makes the next key beside the current one (or reports the one already made) and prints both public keys; nothing changes yet |
| `docktrine-wg rotate switch` | Asks the daemon to switch to the next key in 3 s; it keeps it once the gateway shakes hands with it, or goes back to the old key after a minute |

On the gateway with devices, the daemon is also the network's DNS
(`dns.go`, the config's `dns`): on the gateway's address, port 53, it
answers each device for the `.internal` names it may see, passes other
names to the nameservers of `/etc/resolv.conf`, and answers nobody else.
It follows the saved config within a second of an apply; when it can't
listen (port 53 taken) it tries again every 5 s, and `status` says why
(`dns`).

A peer's endpoint name (the gateway's, on nodes) is resolved by the agent,
not by `wg`: once when there's no endpoint, then only when the handshake
is over 3 minutes old, every 5 minutes until it's fresh. That's how nodes
follow a gateway whose address changed. A failed lookup keeps the address
the interface has. In a container, `/etc/hosts` is a copy made when the
container was created: names belong in DNS.

On the gateway it also opens the load balancer's tcp and udp route ports
(the config's `ports`), and runs for those alone while the network is off:
a config with no interface name has only ports. With ufw or no firewall
manager they go in its chain `DOCKTRINE-LB-INPUT` (iptables and ip6tables,
jumped to first from `INPUT`), so `ufw status` doesn't list them; with
firewalld (its nftables table is there) they're added to the default
zone's runtime config over the system D-Bus, never `--permanent`, which
needs `/run/dbus/system_bus_socket` mounted (Docktrine recreates the
container with it when the report says firewalld). A port firewalld had
open already is the user's and is never removed. A port that can't be
opened is a warning, not a failed apply.

The firewall chains are its own (`DOCKTRINE-WG-*`, in the filter and nat
tables, and ip6tables for a chain marked `ipv6`): it fills each in one go
with `iptables-restore --noflush`, puts a jump to it first in its parent
chain, and removes any it no longer lists. A chain with an `or_from` is
jumped to from there while its parent doesn't exist (`DOCKER-USER`, before
Docker starts). `DOCKTRINE-WG-ISOLATE`, on a node with isolation on, drops its containers' connections to apps' old private routes on the gateway. The `DOCKTRINE-WG-SVC-*` ones are private services'
([rules](../lb/bench/README.md#the-rules)). For a service with a
replica on the node itself, the agent reads Docker's DNAT rule for the
replica's node port (`iptables -t nat -S DOCKER`) to find the container,
and the daemon looks again every 2 s, so consumers on the node follow it
across restarts and deploys straight, not through the gateway. It uses `iptables-nft` or `iptables-legacy`, whichever
holds the host's rules (`DOCKTRINE_WG_IPTABLES` overrides it).

## The ingress's socket filter

`docktrine-wg socket` (`socket.go`) has nothing to do with WireGuard; it's in
this image so that nodes need no other. Docktrine runs it as
`docktrine-socket` when it installs a node's ingress, without a network,
capabilities or a writable filesystem. It has Docker's socket, and listens on
`/run/docktrine-socket/docker.sock`, in a volume the ingress mounts.

It answers `_ping`, `version`, the list of containers, one container, and the
events of containers, each only with the options Traefik uses, and cuts the
answers to what Traefik reads. Of the events it passes on starts, stops and
health. Everything else gets a 403 and a line in its log, so if a new Traefik
version needs more, `docker logs docktrine-socket` says what. Design:
[container security](../docs/containers.md#the-ingress-and-docker).

## Names for containers in gVisor

`docktrine-wg names` (`names.go`) is DNS for an environment's containers that
[run in gVisor](../docs/manifest.md#running-in-gvisor), which can't reach
Docker's own on 127.0.0.11. Docktrine runs one per environment that needs it,
`docktrine-<app>-<env>-resolver`, on the environment's network with a fixed
address. It passes queries on to its own 127.0.0.11, over UDP and TCP, and has
no capabilities, mounts or writable filesystem.
`scripts/test-sandbox.sh` tests it with real containers. Design:
[container security](../docs/containers.md#gvisor).

## Build and test

It shares `internal/wgnet` with Docktrine, so it builds from the
repository's root:

```bash
docker build -f wg/Dockerfile -t docktrine-wg .
wg/smoke-test.sh docktrine-wg      # or with no argument, to build first
```

`wg/socket-test.sh docktrine-wg` tests the socket filter with a real Traefik on
a throwaway node (`docker:dind`), and `wg/node-ports-test.sh docktrine-wg` the
report on who connects to a node's own ports. `wg/close-ports-test.sh docktrine-wg` closes
them on three nodes at once, with no firewall, ufw and firewalld (about a minute).

The smoke test needs `jq` and the host's `wireguard` module (`sudo modprobe
wireguard`; containers can't load it) and touches only the containers,
volumes and network it makes (`wg-smoke-*`): each agent shares the
namespace of a stand-in host container. Releases publish
`ghcr.io/zeptile/docktrine-wg` with Docktrine's tags; see
[docs/releasing.md](../docs/releasing.md).
