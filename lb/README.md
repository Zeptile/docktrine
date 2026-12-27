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
- Docktrine runs it as root with `NET_BIND_SERVICE` only, a read-only
  filesystem and no new privileges (`hostConfig` in
  `internal/lb/gateway/swap.go`; `lb/smoke-test.sh` has the same limits).
  Only the two volumes and `/tmp` can be written. The firewall needs `/tmp`:
  it keeps uploads there while it inspects them, and a config with the
  firewall on is refused without it.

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
  firewall, and `"rate_limits": true` that it has `docktrine_limit`,
  and `"bans": true` that it has `docktrine_ban`.
- `http.handlers.docktrine_limit`, rate limits (below).
- `http.handlers.docktrine_ban`, temporary bans (below), and
  `/docktrine/bans` on the admin socket.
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

What it costs (CPU and memory, by request and body): [bench/README.md](bench/README.md#the-firewall).

**Checks.** `POST /docktrine/waf/check` says what a route's firewall would
answer, before any visitor asks:

```json
{"firewall": {"paranoia": 1, "exclusions": [{"rule": 942100, "path": "/search"}]},
 "requests": [{"name": "save", "method": "POST", "target": "/api/pages",
               "headers": {"Content-Type": "application/json"}, "body": "{}",
               "protocol": "HTTP/2.0"}]}
```

- `firewall` is the handler's settings without `handler`; `route` and `mode`
  are ignored: it judges as `block`. The virtual patches are the running
  config's. The WAF is built for the check and thrown away; no event, ban or
  count is kept.
- A body that isn't text goes in `body_base64`. `Content-Length` is always the
  body's own. `protocol` is `HTTP/1.1` (default), `HTTP/2.0` or `HTTP/3.0`.
- `results` has one per request, in order: `checked`, `status`, `passed` and
  `events`, also of a request that passed. `checked: false` says nothing about
  the request: `error` has why (Go's server would refuse it with a 400), or
  the answer's `stopped` does.
- At most 1,000 requests and 8 MiB. It stops, between two requests, after 30
  seconds or 10,000 events. One check or patch test at a time: 429 for another.
- `GET /docktrine/state` says `"waf_checks": true` when the image has it.

## Rate limits

`docktrine_limit` counts a route's requests per visitor, ahead of basic auth
and the firewall:

```json
{"handler": "docktrine_limit", "route": "12", "limits": [
  {"path": "/login", "methods": ["POST"], "requests": 10, "per": "1m", "mode": "block"}]}
```

- Every limit that matches counts the request; past one in `block` the
  answer is a 429 with `Retry-After`. `detect` only logs.
- A visitor is Caddy's client address (so trusted proxies count): IPv4, or
  the /64 of an IPv6 one.
- A sliding window made of two fixed ones. Refused requests don't count.
- Paths are compared decoded, cleaned (`//`, `.`, `..`, `;parameters`) and in
  any case.
- Counters belong to the process, not the config: a limit with the same
  route, path, methods, time and mode goes on after a load, also when its
  number of requests changed. At most 131,072, in 16 shards; the least
  recently used go first.
- Hits are events with rule 429, in the firewall's ring: one every 10 s for
  each visitor and limit, 10 a second in all (after a burst of 100).

What they cost: [bench/README.md](bench/README.md#rate-limits).

## Bans

`docktrine_ban` is first in a route: it refuses banned visitors with a 403,
and marks the request so that what `docktrine_limit` or `docktrine_waf`
refuses further down counts against its visitor. Only routes with it refuse
or count.

```json
{"handler": "docktrine_ban", "route": "12"}
```

The policy and the bans aren't in the config. They're in the process, set
over the admin socket, and gone after a restart until Docktrine gives them
back:

- `GET /docktrine/bans?after=<seq>`: the bans that changed since, with
  `started` (another time: the gateway restarted) and the `policy`'s hash.
- `PUT /docktrine/bans`: `{"policy": {...}, "bans": [...]}`, either or both.
  A ban that's older than the visitor's own is ignored.
- `DELETE /docktrine/bans?address=<address>` lifts one.

A new ban is an event with rule 403. A request that passes costs about 60 ns
and no allocation.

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

The smoke test runs the image with the limits above and reads them from
inside. It checks the compiled-in modules, that the admin API is on the
socket and never on TCP 2019, and that HTTP, HTTPS, HTTP/3, TCP and UDP
routes and the firewall work. Then it checks that they still do after a
restart and in a new container on the same `/data`. It uses only containers, volumes
and a network named `lb-smoke-*`, and removes them when it's done. CI runs
it on every pull request.

`lb/test-render.sh` checks the configs Docktrine renders (`internal/lb`)
against the image: it loads them through Docktrine's admin client and sends
requests through them to whoami backends (redirects, certificates,
precedence, forwarded headers, basic auth, refused configs, failover, backup
backends, and the docktrine module: backends added, drained, removed and
weighed under load with a WebSocket and a TCP connection open on other
routes, then a backend killed and the gateway restarted with no pushes; the
firewall in detect, block and off, an exclusion and the body limit; rate
limits by path, through a reload and behind a trusted proxy). It
needs Go, uses only things named `lb-render-*`, and isn't in CI yet.
