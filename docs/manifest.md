# docktrine.yaml

Each repository describes how it runs in a `docktrine.yaml`. `docktrine init`
writes a starting one.

```yaml
app: invoicer                  # lowercase letters, digits and dashes

# Exactly one of build, image or compose:
build:
  dockerfile: Dockerfile       # default: Dockerfile
  context: .                   # default: .
  platform: linux/amd64        # default: what the environment's node runs
  args:
    NODE_ENV: production
# image: ghcr.io/acme/tool:1.4  # run a prebuilt image instead
# compose: docker-compose.yml   # see "Compose apps" below

environments:
  dev:
    node: onsite               # a node name in Docktrine
    hostnames: [invoicer.dev.example.com]
    port: 8080                 # container port the hostnames route to
    publish: ["8080:8080"]     # also reachable on the node itself
    env:
      LOG_LEVEL: debug

  prod:
    node: node1
    hostnames: [invoicer.example.com, www.invoicer.example.com]
    port: 8080
    secrets: [DATABASE_URL, STRIPE_KEY]
    volumes:
      - data:/app/data         # named volume, kept across deploys
    healthcheck: /healthz
    command: ["node", "server.js", "--cluster"]

  preview:                     # optional, see "Preview environments"
    node: onsite
    hostnames: ["{branch}.invoicer.dev.example.com"]
    port: 8080
    ttl: 72h
```

| Field | Meaning |
| --- | --- |
| `node` | The node (compute machine) the environment runs on. Required. |
| `hostnames` | Public hostnames. Requires `port`, or `expose` for compose apps. |
| `port` | The port the app listens on inside the container. |
| `publish` | Ports to open on the node, as `[address:]hostPort:containerPort[/udp]`, to reach the app without a hostname. See [Publishing ports](#publishing-ports). Not available for previews. |
| `http` | Options of the hostnames' route on Docktrine's load balancer: `max_body`, `headers`, `allow`/`deny`. See [HTTP options](#http-options). |
| `routes` | TCP and UDP ports on the gateway that reach the app through the load balancer. See [TCP and UDP routes](#tcp-and-udp-routes). Not available for previews. |
| `env` | Plain environment variables, committed with the repository. |
| `secrets` | Names of secrets to inject as environment variables. Values live in Docktrine, never in the repository. |
| `volumes` | `name:/path` is a volume of the environment's own (`invoicer-prod-data`), kept across deploys. `/host/path:/path` mounts a node directory. |
| `healthcheck` | An HTTP path that must answer before the new version takes traffic. Checked with `wget` or `curl` inside the container (distroless images have neither). Without one, the container just has to stay up 10 seconds. |
| `command` | Overrides the image's command. |
| `backup` | When deploys back up the volumes first, and how many backups to keep. See [Backups](operations.md#backups). |
| `ttl` | Preview environments only. How long a preview lives after its last deploy, e.g. `72h`. |

Paths are relative to `docktrine.yaml`. Unknown fields are rejected, so typos fail loudly.

## Publishing ports

`publish: ["8080:80"]` opens the container's port 80 at port 8080 of the
node, handy before an app has a hostname.

- Anyone who can reach the node can use it, and Docker bypasses firewalls
  like `ufw`. `127.0.0.1:8080:80` keeps it local.
- Only one container can hold a port, so image redeploys have a short
  outage (the old container comes back if the new one fails).
- In compose apps the ports go to `expose.service`.

## HTTP options

With Docktrine's load balancer in front (`router: lb`, or a hostname moved
over from NPM), `http:` sets options on the route of all the environment's
hostnames:

```yaml
    hostnames: [notes.example.com]
    http:
      max_body: 2GB                  # larger request bodies get 413
      headers: { X-Frame-Options: DENY }   # set on every response
      allow: [203.0.113.0/24]        # everyone else gets 403
      deny: [203.0.113.66]           # checked first
```

There are no path rules: the node's ingress routes by hostname only.

## TCP and UDP routes

`routes:` puts a TCP or UDP port of the gateway in front of a container
port, for databases, game servers, DNS or anything that isn't HTTP:

```yaml
environments:
  production:
    node: n1
    routes:
      - port: 5432                   # on the gateway
        service: db                  # compose apps; default: expose.service
        target: 5432                 # the container's port; default: port
        tls: auto                    # tcp: none (default), auto, passthrough, certificate:<id>
        hostnames: [db.notes.example.com]
        options: { starttls: postgres, allow: [198.51.100.7/32] }
      - port: 27015
        protocol: udp                # default tcp
        service: game
        options: { idle_timeout: 2m, proxy_protocol: v2 }
```

- **An admin allows the ports first.** Apps may only take gateway ports in
  the load balancer's app ports (`docktrine routes app-ports
  5432,27000-27100`), empty by default. A deploy asking for another port
  fails and says so.
- **The node must be on the WireGuard network** (`docktrine network join
  <node>`). The container's port is published on the node's private
  address only, at a port Docktrine picks from 40000-40999 and keeps across
  deploys, and the node's firewall lets the gateway alone in to it. On the
  gateway's own machine it's published on `127.0.0.1`.
- **One environment per port.** A port another app or a custom route holds
  fails the deploy before anything changes, and names the owner. TCP routes
  with TLS can share a port when their `hostnames` differ.
- **Deploys and destroys** write and remove the routes, as for hostnames.
  The gateway opens the port in its own firewall; a cloud provider's
  firewall in front of it is yours to open.
- **UDP sessions restart** whenever the load balancer loads a new config:
  clients are still answered, from a new gateway port.
- `publish:` still opens a port on the node itself. A deploy that does both
  for the same container port says so in its log; drop it from `publish:`
  once clients use the gateway.
- **After a node reboots**, a container whose port is bound to the node's
  private address can fail to start (Docker started it before WireGuard
  was up) and isn't retried: redeploy, or `docker start` it on the node.
- The gateway's own machine, added as an SSH node, can't use `routes:` yet
  (it isn't on the private network): see [moving a published
  port](routes.md#moving-a-published-port-to-the-gateway).
- `tls` and `options` are as in [custom TCP routes](routes.md#tcp-and-udp-routes):
  `starttls: postgres` for Postgres behind `tls: auto`, `alpn`,
  `allow`/`deny`, `idle_timeout` (UDP) and `proxy_protocol` (`v1` for TCP,
  `v2`), only for backends that expect it.

## Images and tags

With `build`, `docktrine deploy` builds `<registry>/<app>:<tag>` for the
node's platform and pushes it to the [built-in registry](server.md#built-in-registry)
(`docktrine.example.com/<app>:<tag>`), logging Docker in the first time.
The tag is the short git commit (`-dirty` with uncommitted changes), or `--tag`.

`--no-build` deploys a tag that's already pushed, e.g. exactly what you
tested on dev.

## Compose apps

```yaml
app: analytics
compose: docker-compose.yml
expose:
  service: web                 # the service hostnames route to
  port: 3000
environments:
  prod:
    node: node1
    hostnames: [analytics.example.com]
    env:
      REDIS_PASSWORD: ...      # available as ${REDIS_PASSWORD} in the compose file
    secrets: [DATABASE_URL]
```

Services with `build:` are built and pushed as
`<registry>/<app>-<service>:<commit>`, and the node runs those images.
`context`, `dockerfile`, `target` and `args` work as in Compose (not remote
contexts), and `rollback` goes back to the images built then:

```yaml
services:
  web:
    build: ./web               # → <registry>/analytics-web:<commit>
  api:
    build: { context: ./api, target: release }
  db:
    image: postgres:17         # pulled as usual
```

Docktrine runs `docker compose up` on the node with an override for its
labels and routing. `env` and `secrets` are available as `${VAR}` and set on
the exposed service. Only changed services are recreated, and each is
briefly down while it is, unlike single-image apps.

## Preview environments

An app with a `preview` environment can deploy any branch as its own
temporary environment:

```sh
git checkout feature/login
docktrine deploy preview       # → preview-feature-login
docktrine destroy preview      # or let the ttl expire
```

`{branch}` becomes the branch in DNS-safe form (`feature-login`). Each
deploy restarts the `ttl`; when it runs out, the preview and its volumes are
removed. Previews share the secrets set on `preview`.

## Secrets

```sh
docktrine secrets set prod DATABASE_URL=postgres://... STRIPE_KEY=sk_live_...
docktrine secrets list prod
docktrine secrets unset prod STRIPE_KEY
```

Values are encrypted (AES-256-GCM) and never shown again; `list` shows
names. Changes apply on the next deploy. A deploy missing a secret fails
before touching what runs, and the UI's Secrets tab flags missing ones.
