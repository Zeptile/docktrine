# docktrine-lb

The load balancer image, `ghcr.io/zeptile/docktrine-lb`: Caddy built with
[xcaddy](https://github.com/caddyserver/xcaddy), plus
[caddy-l4](https://github.com/mholt/caddy-l4) for TCP/UDP and SNI routing,
the [Cloudflare DNS provider](https://github.com/caddy-dns/cloudflare)
for DNS-01, and our own module in [`docktrine/`](docktrine) for replicated
routes' backends (below). The design is in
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
  config when the image answers this.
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
routes, then a backend killed and the gateway restarted with no pushes). It
needs Go, uses only things named `lb-render-*`, and isn't in CI yet.
