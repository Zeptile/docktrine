# docktrine-lb

The load balancer image, `ghcr.io/zeptile/docktrine-lb`: Caddy built with
[xcaddy](https://github.com/caddyserver/xcaddy), plus
[caddy-l4](https://github.com/mholt/caddy-l4) for TCP/UDP and SNI routing,
and the [Cloudflare DNS provider](https://github.com/caddy-dns/cloudflare)
for DNS-01. The design is in
[docs/roadmap/load-balancer.md](../docs/roadmap/load-balancer.md).

## Versions

The image is tagged with Docktrine's version (`v0.3.0`, `0.3.0`, `0.3`,
`latest`) by the Release workflow, so a Docktrine version pins its load
balancer. The Caddy, caddy-l4, Cloudflare provider, xcaddy, Go and Alpine
versions are pinned as `ARG`s at the top of the [Dockerfile](Dockerfile).
To bump one, change the `ARG`, then run the smoke test. caddy-l4 sets the
minimum Go version, so check its `go.mod` when you bump it.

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

## Build and test

```sh
docker build -t docktrine-lb lb                           # native
docker build --platform linux/amd64 -t docktrine-lb lb    # gateway
lb/smoke-test.sh                  # builds docktrine-lb:smoke, then tests it
lb/smoke-test.sh docktrine-lb     # tests an image you already built
```

Caddy is pure Go, so the binary cross-compiles and the image builds for
either architecture without emulation. Only the smoke test needs to run on
the image's own architecture.

The smoke test checks the compiled-in modules, that the admin API is on the
socket and never on TCP 2019, and that an HTTP route and a layer-4 route are
loaded and served. Then it checks that both still work after a restart and
in a new container on the same `/data`. It uses only containers, volumes
and a network named `lb-smoke-*`, and removes them when it's done. CI runs
it on every pull request.

`lb/test-render.sh` checks the configs Docktrine renders (`internal/lb`)
against the image: it loads them through Docktrine's admin client and sends
requests through them to whoami backends (redirects, certificates,
precedence, forwarded headers, basic auth, refused configs). It needs Go,
uses only things named `lb-render-*`, and isn't in CI yet.
