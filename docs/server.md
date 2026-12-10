# Server configuration

The server reads its settings from environment variables. The template with
comments is [deploy/.env.example](../deploy/.env.example). To run Docktrine
on a gateway, see [deploy/README.md](../deploy/README.md).

| Variable | Purpose |
| --- | --- |
| `DOCKTRINE_URL` | Where people and nodes reach Docktrine, e.g. `https://docktrine.example.com`. Install commands for new nodes use it (otherwise the address the UI was opened at), and so do invite links printed by `docktrine-api invite`. |
| `DOCKTRINE_PUBLIC_IP` | Optional. The gateway's public IPs, comma-separated (IPv4 and IPv6), which app hostnames should resolve to. The [DNS check](launching.md#dns-check) otherwise uses what `DOCKTRINE_URL`'s host resolves to; set this when that host is behind Cloudflare's proxy or only has private addresses. |
| `DOCKTRINE_REGISTRY` | Optional. An external registry, like `ghcr.io/your-org`, that `docktrine deploy` pushes to instead of the [built-in registry](#built-in-registry). |
| `DOCKTRINE_REGISTRY_USER`, `DOCKTRINE_REGISTRY_PASSWORD` | Login for the external registry, if pulls need one. |
| `DOCKTRINE_BUILTIN_REGISTRY` | Set to `false` to turn the built-in registry off. On by default. |
| `DOCKTRINE_REGISTRY_HOST` | Optional. A hostname of the built-in registry's own, served over HTTPS by the same Docktrine, when `DOCKTRINE_URL`'s can't take large uploads (see [Cloudflare](#reverse-proxy-settings)). Defaults to `DOCKTRINE_URL`'s host. |
| `DOCKTRINE_NPM_URL`, `DOCKTRINE_NPM_EMAIL`, `DOCKTRINE_NPM_PASSWORD` | NPM admin API, used to create proxy hosts and certificates. |
| `DOCKTRINE_LETSENCRYPT_EMAIL` | Contact address for new Let's Encrypt certificates. |
| `DOCKTRINE_NPM_CERTIFICATE_ID` | Optional. Reuse an existing certificate, such as a wildcard, instead of requesting one per hostname. |
| `DOCKTRINE_SECRET_KEY` | Master key for secrets: 64 hex characters from `openssl rand -hex 32`. If unset, Docktrine generates `data/secret.key` on first start. Losing this key means losing every stored secret. |
| `CONFIG_PATH` | Where the database and keys are kept. Defaults to `data`. |
| `DOCKTRINE_STACKS_DIR` | Where nodes keep the files of compose stacks launched from Git. Defaults to `/var/lib/docktrine/stacks`. |
| `DOCKTRINE_UPDATE_INTERVAL` | How often to check environments for updates, e.g. `12h`. Defaults to `6h`; `off` leaves only the checks you ask for. |
| `DOCKTRINE_MCP` | Set to `false` to turn off the [MCP server](mcp.md) at `/mcp`. On by default; it only accepts API keys. |
| `DOCKTRINE_BACKUPS_DIR` | Where nodes keep backups of volumes. Defaults to `/var/lib/docktrine/backups`. |
| `DOCKTRINE_AUDIT_RETENTION_DAYS` | How long the [audit log](access.md#audit-log) keeps entries. Defaults to `365`; `0` keeps everything. |
| `DOCKTRINE_BACKUPS_KEEP` | How many backups each environment keeps, unless it sets its own. Defaults to `5`. |
| `PORT` | Port the API and UI listen on. Defaults to `3000`. |

## Built-in registry

Docktrine keeps your app images itself. The registry answers at Docktrine's
own address, behind the same reverse proxy and certificate as the UI, so
images are named after `DOCKTRINE_URL`'s host:

```
docktrine.example.com/shop:1.4
docktrine.example.com/shop/worker:1.4
```

Nothing has to be set up on your machine or on nodes: it's HTTPS, so Docker
needs no `insecure-registries`, and nodes pull with a short-lived credential
Docktrine gives them on each deploy. `docktrine deploy` pushes there when
`DOCKTRINE_REGISTRY` isn't set. In local development Docker talks plain HTTP
to `localhost:3000`, which it allows by default.

Images live under `data/registry` with the rest of Docktrine's data, so back
up `data/` as before. The **Registry** page lists repositories and tags,
how much space they take, who pushed them and which environments run them.

### Logging in

The registry takes an API key as the password; any username works.

```sh
docktrine registry                      # logs Docker in with the CLI's key
docker push docktrine.example.com/shop:1.4
```

Or with Docker alone: `docker login docktrine.example.com`, with an API key as
the password. **Registry → Push an image** can make a key just for Docker.
Passwords for signing in to the UI don't work here, since Docker stores what
it's given on disk; a key can be revoked on its own.

Behind the scenes, Docker gets a token from `/v2/token` that lasts 15 minutes
and allows what the key's owner may do. Revoking a key or suspending its
owner stops new tokens at once; tokens already issued run out within 15
minutes.

### Who can do what

An image belongs to the app its first path component names: `shop` and
`shop/worker` are app `shop`'s. Grants on `app:shop` cover them; grants on a
server or one environment don't.

| Permission | Allows | Built-in roles |
| --- | --- | --- |
| `registry.pull` | Pull, and see the images on the Registry page | viewer, deployer, admin |
| `registry.push` | Push | deployer, admin |
| `registry.delete` | Delete tags. Granted everywhere, also cleaning up unused space | admin |

Pushes, tag deletions, cleanups and refused requests are in the
[audit log](access.md#audit-log).

### Cleaning up

Deleting a tag doesn't free space at once: the layers may be shared with
other images. **Clean up** on the Registry page,
removes layers no image refers to, uploads that never finished, and images
no tag points to any more (such as what `latest` pointed to before the last
push). It never removes a layer an image still refers to, an image an
environment runs by digest, or anything pushed in the last hour, so pushes in
progress are safe. Once a day Docktrine also removes unreferenced layers and
abandoned uploads by itself, keeping untagged images.

### Reverse proxy settings

Layers can be gigabytes, and Nginx limits request bodies to 1 MB by default.
In Nginx Proxy Manager, open Docktrine's proxy host, and in the **Advanced**
tab add:

```nginx
client_max_body_size 0;
proxy_request_buffering off;
proxy_read_timeout 900s;
proxy_send_timeout 900s;
```

The same lines go in the `server` block of a plain Nginx setup. Caddy and
Traefik don't limit request bodies by default.

**Cloudflare:** with the proxy on (orange cloud), Cloudflare refuses request
bodies over 100 MB on the Free and Pro plans, so pushing a large layer fails
with `413`. Give the registry a hostname of its own that Cloudflare only
resolves (grey cloud), like `registry.example.com`: point it at the gateway,
add it to Docktrine's proxy host in NPM (with a certificate that covers it),
and set `DOCKTRINE_REGISTRY_HOST=registry.example.com`. Images are then named
`registry.example.com/<app>:<tag>`. Pulls through the proxy aren't affected,
but nodes use the registry's hostname too.

### Using an external registry instead

Set `DOCKTRINE_REGISTRY` to keep pushing elsewhere, like `ghcr.io/your-org`,
with `DOCKTRINE_REGISTRY_USER` and `DOCKTRINE_REGISTRY_PASSWORD` if nodes need
a login to pull. The built-in registry keeps working alongside it; set
`DOCKTRINE_BUILTIN_REGISTRY=false` to turn it off.

### Moving images from another registry

To copy an image over, from any registry your Docker can reach, including an
old one over plain HTTP:

```sh
docker pull registry.lan:5000/shop:1.4
docker tag registry.lan:5000/shop:1.4 docktrine.example.com/shop:1.4
docker push docktrine.example.com/shop:1.4
```

This copies the platform Docker pulls. For images built for several
platforms, use `docker buildx imagetools create -t docktrine.example.com/shop:1.4
registry.lan:5000/shop:1.4`. Then unset `DOCKTRINE_REGISTRY`, restart
Docktrine, and deploy: environments pick up the new image names on their next
`docktrine deploy`. Environments launched from the UI keep their old image
name until you change it under **Configure**.
