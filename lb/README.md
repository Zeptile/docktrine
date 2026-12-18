# docktrine-lb

The load balancer image, `ghcr.io/zeptile/docktrine-lb`: Caddy built with
[xcaddy](https://github.com/caddyserver/xcaddy), plus
[caddy-l4](https://github.com/mholt/caddy-l4) for TCP/UDP and SNI routing,
the [Cloudflare DNS provider](https://github.com/caddy-dns/cloudflare)
for DNS-01, and our own module in [`docktrine/`](docktrine) for replicated
routes' backends, traffic counters and the firewall (below). The design is in
[docs/roadmap/load-balancer.md](../docs/roadmap/load-balancer.md).

## Versions

The image is tagged with Docktrine's version (`v0.3.0`, `0.3.0`, `0.3`,
`latest`) by the Release workflow, so a Docktrine version pins its load
balancer. The Caddy, caddy-l4, Cloudflare provider, xcaddy, Go and Alpine
versions are pinned as `ARG`s at the top of the [Dockerfile](Dockerfile).
To bump one, change the `ARG`, then run the smoke test. caddy-l4 sets the
minimum Go version, so check its `go.mod` when you bump it. Caddy's and
caddy-l4's versions are also in `docktrine/go.mod`: a test fails until they
match.

The Caddy version is also in the image label
`software.zeptile.docktrine.caddy-version`, and `caddy version` prints it.

The firewall's [Coraza](https://github.com/corazawaf/coraza) and
[Core Rule Set](https://github.com/corazawaf/coraza-coreruleset) (the
`crs/v4` module, tagged with the rule set's version) are pinned the same way:
`CORAZA_VERSION` and `CRS_VERSION`, also in `docktrine/go.mod`, checked by
the same test. The rule set's version is in the label
`software.zeptile.docktrine.crs-version`.

## How it runs

- `caddy run --resume`: the first start has an empty config, and later
  starts resume the last loaded config from `/data`.
- The admin API listens only on `/run/docktrine-lb/admin.sock`, mode `0600`
  (root only). `CADDY_ADMIN` sets this as the default, so even a config
  loaded with no `admin` block keeps it off TCP.
- `/data` holds the certificates, ACME accounts and the autosaved config
  (`/data/config/caddy/autosave.json`).
- Both `/data` and `/run/docktrine-lb` are volumes. Docktrine mounts the
  socket directory too.

## The docktrine module

`docktrine/` is a Go module of its own, compiled in by xcaddy from the build
context. It adds:

- `http.reverse_proxy.upstreams.docktrine`, the upstream source of a
  replicated route (`"dynamic_upstreams": {"source": "docktrine", "route":
  "<id>"}`): the route's healthy backends that aren't draining, each
  repeated by its weight.
- `admin.api.docktrine`, on the admin socket: `GET /docktrine/upstreams`,
  `PUT` and `DELETE /docktrine/upstreams/<route>`. Docktrine sets lists
  there; none of them loads a config, so WebSockets stay open.
- `http.handlers.docktrine_traffic`, around each HTTP route
  (`{"handler": "docktrine_traffic", "route": "<id>"}`): counts requests,
  errors, latency and requests per backend. Counters stay through config
  loads.
- `http.reverse_proxy.selection_policies.docktrine_tiers` and
  `layer4.proxy.selection_policies.docktrine_tiers`, for backup backends
  (`{"policy": "docktrine_tiers", "main": 2, "inner": {"policy":
  "round_robin"}}`): the inner policy picks among the first `main`
  upstreams, and among the rest only when every main one is down. Main ones
  that are only at `max_requests` aren't down. Docktrine only puts it in a
  config when `GET /docktrine/state` says `"tiers": true`.
- `GET /docktrine/state`: those counters, every backend's health and requests
  in flight, and what caddy-l4 counts. Docktrine only puts the handler in a
  config when the image answers this. `"waf": true` says the image has the
  firewall.
- `http.handlers.docktrine_waf`, the firewall (below), and
  `GET /docktrine/waf/events?after=<seq>&limit=<n>` on the admin socket.
- Its own active health checks (Caddy runs none for dynamic upstreams), and
  a state file, `/data/docktrine/upstreams.json`, so a gateway restarted
  while Docktrine is down routes with its last lists.

It has no `go.sum`: xcaddy resolves its dependencies (Caddy's and
caddy-l4's) when it builds. Its unit tests fetch them with `-mod=mod`:

```sh
cd lb/docktrine && GOFLAGS=-mod=mod go test -race ./...
```

That writes a `go.sum` and fills in `go.mod`; don't commit either (or run
them in a copy of `lb/`: one test compares `go.mod` with the Dockerfile).

## The firewall

`docktrine_waf` inspects a route's requests with Coraza and the OWASP Core
Rule Set, embedded in the binary. The design is in
[docs/roadmap/waf.md](../docs/roadmap/waf.md).

```json
{"handler": "docktrine_waf", "route": "12", "mode": "detect",
 "paranoia": 1, "body_limit": 131072,
 "over_limit": {"uploads": "pass", "others": "refuse"},
 "exclusions": [{"rule": 942100, "path": "/search"}]}
```

- `mode`: `off`, `detect` (log, never change the request or response) or
  `block` (the rules' status, 403; 413 for a body `over_limit` refuses).
- `paranoia`: 1 (default) to 4.
- `body_limit`: bytes of a body inspected (default 128 KiB, at most 1 GiB),
  in memory. Past it, `over_limit` says what happens: `uploads`
  (`multipart/form-data` and `application/octet-stream`, or
  `upload_types`) `pass` by default, inspected up to the limit; `others`
  (JSON, forms, XML, anything else) are `refuse`d: 413 in block mode,
  logged in detect. Either way the whole body goes on to the backend.
- `exclusions`: a rule ID turned off for the route, or only under a path
  prefix.
- Upload types are allowed content types and inspected raw: the Core Rule
  Set would read any unknown body as a form, and a file's bytes look like
  attacks.
- Responses are never inspected.

Every route with the same settings (all but `route`) shares one compiled
WAF, kept through config loads while a route uses it.

**Events.** A request makes an event for each rule it matched (the anomaly
score rules, 949 and 980, only mark the others `would_block`), or one with
rule 0 for a body `over_limit` refuses. Each has a sequence number, the
time, a request ID shared by one request's events, the route, client
address (Caddy's, so trusted proxies count), method, host, path, rule ID,
message, severity, what matched (the variable and up to 128 bytes of its
value, after the rule's transformations), `blocked`, `would_block` and
`over_limit`. Nothing else of a request is kept. The last 10,000 are kept
in memory; `GET /docktrine/waf/events?after=<seq>` returns up to 1,000 at a
time (`limit`), with `more`, `lost` (events after `after` already pushed
out of the ring) and `started`: a new value means the gateway restarted and
`seq` started again from 1.

### What it costs

Measured on 2026-12-18 with [`bench/bench-waf.sh`](bench/bench-waf.sh) on
the same machine as the [benchmarks](bench/README.md) (Apple M1 Max, arm64;
docktrine-lb built from this branch, Coraza v3.8.2, CRS v4.31.0, paranoia
1, detect), the proxy on two cores, and with `BenchmarkInspect` in
`docktrine/` (one core).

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

## Build and test

```sh
docker build -t docktrine-lb lb                           # native
docker build --platform linux/amd64 -t docktrine-lb lb    # gateway
lb/smoke-test.sh                  # builds docktrine-lb:smoke, then tests it
lb/smoke-test.sh docktrine-lb     # tests an image you already built
```

Caddy is pure Go, so the binary cross-compiles. The final stage runs
`apk upgrade` for Alpine's security fixes, so build each architecture on its
own machine (the release workflows do) or with emulation, and run the smoke
test on the image's own architecture.

The smoke test checks the compiled-in modules, that the admin API is on the
socket and never on TCP 2019, and that an HTTP route and a layer-4 route are
loaded and served. Then it checks that both still work after a restart and
in a new container on the same `/data`. It uses only containers, volumes
and a network named `lb-smoke-*`, and removes them when it's done. CI runs
it on every pull request.

`lb/test-render.sh` checks the configs Docktrine renders (`internal/lb`)
against the image: it loads them through Docktrine's admin client and sends
requests through them to whoami backends (redirects, certificates,
precedence, forwarded headers, basic auth, refused configs, failover, backup
backends, and the docktrine module: backends added, drained, removed and
weighed under load with a WebSocket and a TCP connection open on other
routes, then a backend killed and the gateway restarted with no pushes; the
firewall in detect, block and off, an exclusion and the body limit). It
needs Go, uses only things named `lb-render-*`, and isn't in CI yet.
