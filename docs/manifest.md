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
| `env` | Plain environment variables, committed with the repository. |
| `secrets` | Names of secrets to inject as environment variables. Values live in Docktrine, never in the repository. Only the names listed here are injected. |
| `volumes` | `name:/path` creates a named volume scoped to the environment (`data` becomes `invoicer-prod-data`) and keeps it across deploys. `/host/path:/path` bind-mounts a directory on the node. |
| `healthcheck` | An HTTP path that must answer successfully before the new version takes traffic. Docktrine runs `wget` or `curl` inside the container, so the image needs one of them. Distroless and scratch images have neither. Without a health check, the container only has to stay up for 10 seconds. |
| `command` | Overrides the image's command. |
| `backup` | When deploys back up the volumes first, and how many backups to keep. See [Backups](operations.md#backups). |
| `ttl` | Preview environments only. How long a preview lives after its last deploy, e.g. `72h`. |

Paths in the file, such as the build context and compose file, are relative to
`docktrine.yaml`. Unknown fields are rejected, so a typo fails loudly.

## Publishing ports

`publish: ["8080:80"]` makes the container's port 80 reachable at port 8080 of
the node, which is handy for trying an app before it gets a hostname.

- Anyone who can reach the node can use the port, and Docker's rules bypass
  firewalls like `ufw`. `127.0.0.1:8080:80` keeps it to the node itself.
- Only one container can hold a port. For images, a redeploy therefore stops
  the old container before starting the new one, so there is a short outage;
  if the new one fails, the old one is started again.
- In compose apps the ports belong to `expose.service`, and are added to the
  ones the compose file publishes itself.

## Images and tags

With `build`, `docktrine deploy` builds and pushes `<registry>/<app>:<tag>`,
for the platform of the environment's node unless `platform` says otherwise.
The registry is Docktrine's [built-in one](server.md#built-in-registry), at
the server's own address (`docktrine.example.com/<app>:<tag>`), unless the
server sets `DOCKTRINE_REGISTRY`. The first deploy logs Docker in to the
built-in registry with your API key; nothing else to set up. The tag defaults to the
short git commit, with `-dirty` added when there are uncommitted changes.
`--tag` sets it explicitly.

`--no-build` deploys a tag that has already been pushed. For example, you can
deploy to prod exactly what you tested on dev.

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

Services with a `build:` section are built and pushed by `docktrine deploy`,
like a `build` app: each becomes `<registry>/<app>-<service>:<tag>`, and the
compose file sent to the node runs that image instead of building. Contexts,
`dockerfile`, `target` and `args` work as in Compose; remote (git) contexts
don't. Images are tagged with the git commit, so history shows what ran and
`rollback` goes back to the images built then:

```yaml
services:
  web:
    build: ./web               # → <registry>/analytics-web:<commit>
  api:
    build: { context: ./api, target: release }
  db:
    image: postgres:17         # pulled as usual
```

Docktrine runs `docker compose up` on the node with your compose file plus an
override that adds its labels and routing. `env` and `secrets` are available
to the compose file as `${VAR}`, and they are also set on the exposed service.
Only services whose configuration changed are recreated. The deploy succeeds
once the ingress routes to the exposed service.

Compose stops a container before starting its replacement. A changed service
is therefore briefly down during a deploy, unlike single-image apps.

## Preview environments

An app with a `preview` environment can deploy any branch as its own
temporary environment:

```sh
git checkout feature/login
docktrine deploy preview       # → preview-feature-login
docktrine destroy preview      # or let the ttl expire
```

`{branch}` in a hostname becomes the branch name in DNS-safe form, so
`feature/login` becomes `feature-login`. Each deploy restarts the `ttl`. When
it runs out, the preview is removed within about ten minutes, volumes
included. All previews of an app share the secrets set on `preview`.

## Secrets

```sh
docktrine secrets set prod DATABASE_URL=postgres://... STRIPE_KEY=sk_live_...
docktrine secrets list prod
docktrine secrets unset prod STRIPE_KEY
```

Values are encrypted with AES-256-GCM by Docktrine and are never shown
again. `list` shows names only. Changes take effect on the next deploy. A
deploy that needs a secret which isn't set fails immediately, before touching
the running version. The Secrets tab of an environment in the UI flags any
missing secrets.
