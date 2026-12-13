# Load balancer benchmark

How Docktrine's load balancer (`docktrine-lb`, Caddy) compares with Nginx
Proxy Manager, measured against the
[performance targets](roadmap/load-balancer.md#performance-targets). Run it
again with [`lb/bench/bench.sh`](../lb/bench/bench.sh) before each phase
ships, and replace the numbers here.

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
trigger for [leaving Caddy](roadmap/load-balancer.md#engine-caddy).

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
