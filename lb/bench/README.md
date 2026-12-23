# Load balancer benchmark

How Docktrine's load balancer (`docktrine-lb`, Caddy) compares with Nginx
Proxy Manager, and how replicas and backups fail over. Rerun [`bench.sh`](bench.sh) after changing the load balancer,
and replace the numbers here.

## Setup

Measured on 2026-12-12 on one machine: Apple M1 Max (arm64, Asahi Linux
7.3), Docker 29.10. Everything runs in containers on one Docker network,
each on its own performance cores:

- **Backend**: `nginx:1.27-alpine` (CPUs 6-7), a 615-byte page and a 10 MB
  file.
- **Proxy**: `docktrine-lb` from this branch (Caddy 2.11.9) or
  `jc21/nginx-proxy-manager:2.13.5` (CPUs 2-3, or only CPU 2 for the
  handshake run). Both terminate TLS for `bench.test` with an ECDSA P-256
  certificate and forward over HTTP/1.1 to the backend. The load balancer
  gets its config the way Docktrine loads it (`lb.Render`, then the admin
  socket); NPM gets a proxy host through its API, with HTTP/2 on.
- **Client**: [oha](https://github.com/hatoo/oha) 1.17 (CPUs 8-9), 10
  seconds a run.

Docker's bridge sits between every hop, so the absolute numbers include it;
the comparison is what counts. A real gateway uses the host's network.

## Results

| What | Target | docktrine-lb | NPM | |
| --- | --- | --- | --- | --- |
| Added latency, HTTP/1.1 kept-alive, 2,000 req/s | p50 < 1 ms, p99 < 5 ms | +0.43 ms, +2.68 ms | +0.33 ms, +3.14 ms | met |
| Added latency, HTTP/2 kept-alive, 2,000 req/s | p50 < 1 ms, p99 < 5 ms | +0.52 ms, +2.18 ms | +0.44 ms, +3.09 ms | met |
| New TLS handshakes a second, one core | at least NPM's | 3,249 (4,170 with X25519 only) | 3,921 | missed by default, see below |
| Throughput, 10 MB file, 8 connections, 2 cores | the link, not the CPU | 3.1 GB/s (24 Gbit/s) | 2.8 GB/s | met |
| Applying a config with 1,000 routes | < 1 s, no dropped connections | 0.25 s (1 s on a fresh instance) | | time met, see below |
| Applying a config with 10,000 routes | < 5 s | 2.7 to 3.3 s | | met |
| Memory with 1,000 routes and certificates | < 200 MB | 100 MiB (26 MiB with one route) | 107 MiB with one route | met |
| Time from writing a route to it answering | < 2 s | 5 to 10 ms (300 ms with 1,000 routes) | | met |

Added latency is the proxy's p50 and p99 minus the backend's own
(0.14 ms and 0.29 ms over HTTP/1.1). Config times are rendering plus Caddy's
`/load`. "Writing a route to it answering" starts when Docktrine renders the
config after a deploy saved its route, so it leaves out the deploy itself.

Requests a second at full load, kept-alive, 64 connections, 2 cores:
docktrine-lb 15,979, NPM 3,191 (backend alone: 126,532). NPM opens a new
connection to the backend for every request, so at that rate it runs out of
local ports within a minute. The script waits for them to come back between
runs; on a real gateway that limit stays.

## The two misses

**TLS handshakes.** Caddy offers the post-quantum key exchange
X25519MLKEM768 by default, and oha takes it. It costs more than the X25519
that NPM's OpenSSL uses: limited to X25519 (`curves` in the connection
policy), Caddy makes 4,170 handshakes a second, more than NPM's 3,921, with a
lower p99 (14.6 ms against 42 ms by default). Docktrine keeps Caddy's
default: post-quantum key exchange protects today's traffic against later
decryption, and 3,000 new connections a second on one core is far above what
a gateway sees. This can be fixed by configuration, so it isn't the
trigger for [leaving Caddy](../../docs/roadmap/load-balancer.md#engine-caddy).

**Dropped requests while a config loads.** With 500 requests a second over
HTTP/1.1 and 500 over HTTP/2 to a route that doesn't change, through five
loads (1,000, 10,000, 1,000, 10,000 and 1 routes in 40 seconds), 27 of
20,000 HTTP/1.1 requests failed with "connection closed before message
completed" and 40 of 20,000 HTTP/2 requests failed (stream errors and
cancellations), about 0.15%. Caddy finishes requests in flight, but closes
idle kept-alive connections when the old config stops; a request sent on
one at that moment fails. Browsers retry such requests; scripts and
API clients without retries see an error. Configs only load when routes
change (a deploy, a route edit), not on a timer, and a load that changes
nothing is skipped. Going from 10,000 routes back to 1,000 took 2.2 s, as
Caddy stops the bigger config first.

## TCP routes

A [TCP route](../../docs/routes.md#tcp-and-udp-routes) through docktrine-lb against
the same backend's port published by Docker, measured on 2026-12-14 on the
same machine with [`lb/bench/bench-l4.sh`](bench-l4.sh)
(docktrine-lb v0.2.99, plain TCP, no TLS). As on a gateway, docktrine-lb
runs on the host's network and the backend (a Go echo server and a sink,
CPUs 6-7) on a bridge network. The client (CPUs 8-9) runs on the host and
connects to the bridge's address: to the route's port (Caddy on CPUs 2-3,
then the backend) or to the published port (Docker's DNAT, in the kernel).
Two runs; the second's p99s where they differ.

| What | Published port | Through the gateway | |
| --- | --- | --- | --- |
| Round trip on an open connection, 2,000 a second | p50 0.08 ms, p99 0.3-0.6 ms | p50 0.17-0.19 ms, p99 0.6-1.8 ms | +0.1 ms |
| New connection (connect, a byte there and back, close), 500 a second | p50 0.26 ms, p99 1.1-1.8 ms | p50 0.67-0.69 ms, p99 3.1 ms | +0.4 ms |
| Most new connections a second, one proxy core | 62,000 | 5,340 (p99 40-45 ms at that rate) | |
| Throughput, one connection | 8.5 GB/s (68 Gbit/s) | 0.8-0.9 GB/s (6.4-7.3 Gbit/s) | |
| Throughput, 8 connections, 2 proxy cores | 16.9 GB/s (135 Gbit/s) | 2.7 GB/s (21 Gbit/s) | |
| Memory with two routes | | 22 MiB | |

A published port costs nothing measurable here: the kernel rewrites the
address and the bytes never leave it. The load balancer copies every byte
through Caddy, so it adds a tenth of a millisecond to each round trip and
under half a millisecond to a new connection, and one connection tops out
at about 7 Gbit/s on one core. That's above what a gateway's network link
carries (1 to 10 Gbit/s on most servers), so the link is the limit, as for
HTTP. The connection rate is the real cost: about 5,300 new connections a
second on a core, against a database's or game server's tens. A service
that opens thousands of short connections a second (a busy DNS over TCP, a
connection-per-request API) is better left on a published port, or given
more cores.

## Replicas

Requests through a rolling deploy, a rollback and a node that dies, for an
app with [three replicas](../../docs/manifest.md#replicas), measured on 2026-12-15 on
the same machine with [`lb/bench/failover.sh`](failover.sh). A
gateway installed by the installer and three nodes joined over WireGuard,
each a `docker:dind` container (the gateway on CPUs 2-3, the nodes sharing
4-7). The app is nginx, going from `1.27-alpine` to `alpine` and back. The
client runs outside the gateway's Docker (CPUs 8-9), sends GETs over HTTPS
as fast as it can, and counts anything but a 200 as failed.

| | New connection per request, 4 clients | | Kept alive, 16 clients | |
| --- | --- | --- | --- | --- |
| **Phase** | **Requests a second** | **Failed** | **Requests a second** | **Failed** |
| Steady, 3 replicas | 1,564 / 1,643 | 0 | 17,048 | 0 |
| Rolling deploy (30 s) | 2,339 / 2,354 | 0 | 13,927 | 0 |
| Rollback (30 s) | 2,354 / 2,379 | 0 | 13,790 | 0 |
| A node killed, first 15 s | 1,683 / 1,810 | 0 | 17,426 | 0 |
| Node gone, 2 replicas | 1,655 / 1,644 | 0 | 17,535 | 0 |
| Node starts again | 2,368 / 2,320 | 0 | 13,607 | 0 |
| **The whole run** | **421,341 / 395,950 requests** | **0** | **3,248,738 requests** | **0** |

(Two runs with new connections, one kept alive.)

- **Latency:** p99 5 to 6 ms with new connections and 3 to 4 ms kept alive,
  in every phase. The one mark a dead node leaves is the slowest request:
  about 0.26 s, a connection to it that failed and was tried on another
  replica after Caddy's 250 ms.
- **Don't read the rates as capacity.** Everything shares one laptop, so a
  third replica adds no CPU. With 4 clients the load is light enough for
  the CPUs to clock down, which is why the busier phases are *faster*; kept
  alive, the deploy's own work costs a fifth.
- **These are GETs.** A POST that had already reached the dead node would
  have failed: it isn't safe to send twice.

**What does fail requests**, from the same day's rehearsals at 200 requests
a second with new connections:

| What | Failed |
| --- | --- |
| A container stopped by hand while its node stays up | 9 of 14,480, in the first seconds: the node's ingress answers 502 or 504 until the checks catch it |
| The load balancer loading a config (an environment going from one replica to several, or back) | 0 to 4, at that instant |
| Upgrading Docktrine (the gateway's load balancer restarts) | 40: about 0.2 s of refused connections |

## Backups

A custom route with two main backends (n1, n2) and a
[backup](../../docs/routes.md#backup-backends) (n3), measured on 2026-12-17 with
`lb/bench/failover.sh backups` on the same setup as [Replicas](#replicas).
Each backend is an nginx container on a node, reached by the node's own
address and checked every 2 s; 4 clients open a new connection per request,
as fast as they can. "Killed" is `docker kill`. Two runs:

| | HTTP (HTTPS to the gateway) | | TCP | |
| --- | --- | --- | --- | --- |
| **Phase** | **Switch** | **Failed** | **Switch** | **Failed** |
| Both main up, 15 s | | 0 | | 0 |
| n1 killed: n2 takes all | at once | 0 | at once | 4 / 4 |
| n2 killed too: the backup takes over | 0.33 / 0.32 s | 0 | 0.32 / 0.33 s | 4 / 4 |
| n1 starts again: back from the backup | 2.6 / 2.3 s | 0 | 2.8 / 2.4 s | 0 |
| n2 starts again: shared again | 2.6 / 2.2 s | 0 | 2.6 / 2.3 s | 0 |
| **The whole run** | **486,883 / 484,474 requests** | **0** | **379,316 / 389,214 requests** | **8 / 8** |

- **Switch** is from the command to the first answer by the backend that
  takes over, the kill or start itself included. Going to the backup is the
  250 ms before a failed connection is tried again; coming back is two good
  checks.
- **The slowest request** took 0.28 s over HTTP and 0.26 s over TCP: the ones
  that met the dead backend.
- **TCP's failures** are the connections open on a backend when it's killed,
  one per client. The load balancer can't send those again. Over HTTP it can,
  for GETs; a POST would have failed.
- **Back sooner than 30 s after a failure,** a TCP route may stay on its
  backups until the failed connections expire
  ([routes.md](../../docs/routes.md#health-and-traffic)). Here the outages were longer.
- **Don't read the rates as capacity.** TCP did a third of its rate whenever
  one main backend was left. The same route without a backup did too, so it
  isn't the backups.

## Counting traffic

What [measuring each route's traffic](../../docs/routes.md#health-and-traffic) costs,
measured on 2026-12-16 on the same machine with
[`lb/bench/bench-traffic.sh`](bench-traffic.sh): one image, with
and without counting in its config, 10 runs of each in turns, 64 connections
at a steady 2,000 requests a second.

| | Without | With |
| --- | --- | --- |
| CPU time per request | 166.1 us | 167.7 us (+0.9%, less than runs differ) |
| p50 | 0.30 ms | 0.30 ms |
| Failed of 10,000 requests during five config loads | 10 | 5 |

p99 was too noisy to compare (4 to 48 ms, both ways). The counting itself
takes 0.2 us a request in a Go benchmark. There's no figure for
full load: the laptop was throttled that day, and the same config went from
260 to 11,000 requests a second between runs.

## Running it

```sh
lb/bench/bench.sh                          # builds docktrine-lb:bench
lb/bench/bench.sh ghcr.io/zeptile/docktrine-lb:v0.3.0
DURATION=30 PROXY_CPUS=2-3 lb/bench/bench.sh
```

It needs Docker, Go and jq, and about ten minutes. It creates containers,
volumes and a network named `lb-bench-*` and removes them at the end. Raw
oha results go to `dist/lb-bench-results`. `lb/bench` (Go) loads configs and
sets NPM up; `bench apply -curves x25519` gives the handshake comparison
above.

```sh
lb/bench/bench-l4.sh                       # TCP routes; builds docktrine-lb:bench
lb/bench/bench-l4.sh ghcr.io/zeptile/docktrine-lb:v0.3.0
```

It needs Docker, Go, jq and `ss`, and about two minutes. It uses host
ports 17000, 17001, 19000 and 19001 (`ECHO_PORT`, `SINK_PORT`) and creates
containers, volumes and a network named `lb-bench-l4-*`. `bench serve`,
`bench l4` and `bench tcp` are its Go half.

```sh
docker build --build-arg VERSION=v0.2.99 -t ghcr.io/zeptile/docktrine:v0.2.99 .
docker build -t ghcr.io/zeptile/docktrine-lb:v0.2.99 lb
docker build -t ghcr.io/zeptile/docktrine-wg:v0.2.99 -f wg/Dockerfile .
docker pull nginx:1.27-alpine && docker pull nginx:alpine
lb/bench/failover.sh up                    # a gateway and three nodes, 2 minutes
lb/bench/failover.sh run                   # 4 minutes
KEEP=1 CLIENTS=16 lb/bench/failover.sh run
lb/bench/failover.sh backups               # 5 minutes, see Backups
lb/bench/failover.sh down
```

It needs Docker, Go, jq, openssl and WireGuard in the kernel. Any tag will
do (`TAG`), as long as no release has it. Everything is named `lb-drill-*`;
`bench load` is its Go half.

## The firewall

What the firewall (`docktrine_waf`) costs, measured on 2026-12-18 with [`bench-waf.sh`](bench-waf.sh) on
the same machine as the benchmarks above (Apple M1 Max, arm64;
docktrine-lb built from this branch, Coraza v3.8.2, CRS v4.31.0, paranoia
1, detect), the proxy on two cores, and with `BenchmarkInspect` in
`lb/docktrine/` (one core).

| GETs, 2,000 a second, 64 connections | Without | With | Added |
| --- | --- | --- | --- |
| p50 | 0.41 ms | 0.80 ms | +0.39 ms |
| p99 | 8.6 ms | 32.5 ms | +24 ms |
| CPU a request | 237 us | 632 us | +395 us |

| Memory and loading | |
| --- | --- |
| The first WAF | +21 MiB live heap (+30 MiB resident), 0.5 s to build |
| Each more distinct setting | +2.2 MiB live heap (about +4 MiB resident), 0.1 s to build |

Request bodies, 16 in flight, the body limit at the body's size so all of
it is inspected. JSON is a list of records (8 fields each); multipart is one
file of random bytes. CPU and memory are what the firewall adds; memory is
the highest resident memory less the memory at rest, per request in
flight, and includes garbage the Go runtime hadn't collected yet.

| Body | JSON: CPU a request | JSON: memory in flight | Multipart: CPU a request | Multipart: memory in flight |
| --- | --- | --- | --- | --- |
| 16 KiB | 116 ms | 8 MiB | 0.5 ms | 1.8 MiB |
| 64 KiB | 155 ms | 15 MiB | 0.9 ms | 1.8 MiB |
| 256 KiB | 153 ms | 14 MiB | 2.2 ms | 2.5 MiB |
| 1 MiB | 156 ms | 17 MiB | 7.4 ms | 2.8 MiB |
| 8 MiB | 168 ms | 45 MiB | 58 ms | 15 MiB |

What a body costs follows the text the rules read, not its bytes. From
`BenchmarkInspect`, JSON by fields and their length (wall time on one
core):

| JSON | Time |
| --- | --- |
| A GET (for scale) | 1.0 ms |
| 10 fields of 8 bytes | 2.3 ms |
| 100 fields of 8 bytes (1 KiB) | 15 ms |
| 1,000 fields of 8 bytes (17 KiB) | 170 ms |
| 10 fields of 1,000 bytes of text (9 KiB) | 31 ms |
| 100 fields of 1,000 bytes of text (98 KiB) | 284 ms |
| 1,000 fields of 1,000 bytes of text (986 KiB) | 2.9 s |

- **About 3 us of CPU a byte of text, and 170 us a field.** The time is in
  Go's `regexp` running the Core Rule Set's patterns over every argument;
  no single rule dominates. `SecRxPreFilter` (on) halves it; without it
  those times double.
- **Arguments stop at 1,000** (`SecArgumentsLimit`, from Coraza's
  recommended settings), so a body with many fields tops out near 170 ms.
  Past it, rule 200005 matches: every JSON body here from 16 KiB up made
  that event, and block mode refuses such a body with 400.
- **Uploads are cheap:** a file's content isn't matched against the rules,
  so multipart costs about 7 us a KiB.
- **Ordinary traffic is fine on a small gateway:** a GET costs 0.4 ms of
  CPU more, so one core inspects about 2,500 a second, and memory is about
  30 MiB plus 4 MiB a distinct setting.
- **Large text bodies are the risk.** At the 128 KiB default limit, one
  request of text costs up to about 0.4 s of CPU: a few a second fill a
  one-CPU gateway. The body limit Docktrine suggests has to come from the
  CPUs first, memory second.

## Rate limits

What rate limits (`docktrine_limit`) cost, measured on 2026-12-23 with
[`bench-limits.sh`](bench-limits.sh) (`ROUNDS=8`) on the same machine, which
was also running other work: read the differences as "small", not to the
digit. Three limits that match every request, the proxy on two cores.

| GETs, 2,000 a second, 64 connections | Without | With 3 limits |
| --- | --- | --- |
| p50 (mean of 8 runs; they ranged over) | 0.67 ms (0.25 to 1.40) | 0.55 ms (0.32 to 1.44) |
| p99 (mean of 8 runs) | 12.8 ms | 10.8 ms |
| CPU a request | 85.1 us | 87.0 us |

The handler alone, from `BenchmarkLimit` in `lb/docktrine/`, with the store
full of other visitors:

| | One core | 8 cores, all the same visitor |
| --- | --- | --- |
| 1 limit | 0.10 us | 0.16 us |
| 3 limits | 0.18 us | 0.39 us |

The full store (131,072 counters) takes 17.5 MiB of heap
(`BenchmarkLimitMemory`).

## Private services

What the [design](../../docs/roadmap/private-network.md) rests on, measured.

Before the build, on 2026-12-21: a gateway and two nodes as
`docker:dind` (Docker 29.10.2, iptables-nft), WireGuard and the rules set by
hand, with [`lb/bench/private-network.sh`](private-network.sh).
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
| Getting around them through published ports | Possible without the third layer (a service's published port open to the gateway alone), from the provider's node and from the gateway; refused with it |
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

Later in the build, the same with the agent's rules and a real Docktrine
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
