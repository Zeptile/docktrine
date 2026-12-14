# docktrine-wg

The agent that runs WireGuard on Docktrine's gateway (and, from phase 2's
step 5, on nodes). Design: [WireGuard network](../docs/roadmap/load-balancer.md#wireguard-network-phase-2).

It runs with the host's network and `NET_ADMIN`, and makes the kernel's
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
| `docktrine-wg down` | Removes `wg0`, its firewall chains and the saved config; keeps the key |
| `docktrine-wg overlaps <cidr>` | The host's routes that the CIDR would clash with |
| `docktrine-wg probe <host:port>` | The HTTP status the address answers with, from the host's network (on the gateway: the load balancer's path to a node's ingress) |
| `docktrine-wg rotate` | Makes the next key beside the current one (or reports the one already made) and prints both public keys; nothing changes yet |
| `docktrine-wg rotate switch` | Asks the daemon to switch to the next key in 3 s; it keeps it once the gateway shakes hands with it, or goes back to the old key after a minute |

A peer's endpoint name (the gateway's, on nodes) is resolved by the agent,
not by `wg`: once when there's no endpoint, then only when the handshake
is over 3 minutes old, every 5 minutes until it's fresh. That's how nodes
follow a gateway whose address changed. A failed lookup keeps the address
the interface has. In a container, `/etc/hosts` is a copy made when the
container was created: names belong in DNS.

The firewall chains are its own (`DOCKTRINE-WG-*`, filter table): it fills
them, puts a jump to each first in its parent chain, and removes any it
no longer lists. It uses `iptables-nft` or `iptables-legacy`, whichever
holds the host's rules (`DOCKTRINE_WG_IPTABLES` overrides it).

## Build and test

It shares `internal/wgnet` with Docktrine, so it builds from the
repository's root:

```bash
docker build -f wg/Dockerfile -t docktrine-wg .
wg/smoke-test.sh docktrine-wg      # or with no argument, to build first
```

The smoke test needs the host's `wireguard` module (`sudo modprobe
wireguard`; containers can't load it) and touches only the containers,
volumes and network it makes (`wg-smoke-*`): each agent shares the
namespace of a stand-in host container. Releases publish
`ghcr.io/zeptile/docktrine-wg` with Docktrine's tags; see
[docs/releasing.md](../docs/releasing.md).
